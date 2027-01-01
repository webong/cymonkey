package devices

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"sync"
	"time"

	"cymonkey/src/board/extguest"
	"jangolova/devicekit"
	"jangolova/devicekit/device"

	"github.com/webong/ext/pkg/ext-go/engine/plugin"
)

// The bounds of ext.system.audio/v1: interleaved stereo PCM16 at 48 kHz.
const (
	audioPacketBytes = 3840
	audioFrameBytes  = 4
	audioSessionMS   = 300_000
	audioPoll        = 10 * time.Millisecond
)

var (
	audioContract      = plugin.ContractRef{Name: "ext.system.audio", Version: "v1"}
	audioGrantContract = plugin.ContractRef{Name: "ext.system.audio.grant", Version: "v1"}
)

type audioEndpoint struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Direction string `json:"direction"`
}

// NativeAudioOptions selects an installed package that serves
// ext.system.audio/v1 and the endpoints the host approved. Remote actions
// cannot choose a package or an endpoint.
type NativeAudioOptions struct {
	ID, Name, Package                              string
	SystemSource, MicrophoneSource, PlaybackSource string
	SystemCapture, Microphone, Playback            bool

	open guestOpener
}

func NativeAudio(o NativeAudioOptions) (*device.Provider, error) {
	if o.ID == "" || o.Package == "" {
		return nil, errors.New("native audio requires an ID and an installed Ext audio package")
	}
	type source struct{ endpoint, direction string }
	enabled := map[devicekit.Capability]source{}
	for _, v := range []struct {
		on       bool
		cap      devicekit.Capability
		endpoint string
		label    string
	}{
		{o.SystemCapture, devicekit.AudioCapture, o.SystemSource, "systemSource"},
		{o.Microphone, devicekit.AudioMicrophone, o.MicrophoneSource, "microphoneSource"},
		{o.Playback, devicekit.AudioPlayback, o.PlaybackSource, "playbackSource"},
	} {
		if !v.on {
			continue
		}
		if v.endpoint == "" {
			return nil, fmt.Errorf("native audio requires %s, an endpoint ID from audio.describe", v.label)
		}
		direction := "capture"
		if v.cap == devicekit.AudioPlayback {
			direction = "playback"
		}
		enabled[v.cap] = source{v.endpoint, direction}
	}
	if o.open == nil {
		selection := extguest.Selection{Package: o.Package, Contract: audioContract, Protocol: "ext.system.audio/v1"}
		if err := checkInstalled(selection); err != nil {
			return nil, err
		}
		o.open = openInstalled(selection)
	}
	caps := []devicekit.CapabilityDescriptor{device.Descriptor(devicekit.AudioDescribe, device.EmptySchema, false)}
	for cap := range enabled {
		caps = append(caps, device.Descriptor(cap, `{"type":"object","properties":{"encoding":{"enum":["pcm","pcmu"]}},"additionalProperties":false}`, false))
	}
	return &device.Provider{ProviderID: o.ID, Device: devicekit.Device{ID: "audio", Kind: "audio", Name: o.Name, Capabilities: caps}, Bind: func(context.Context, devicekit.Grant) (device.Binding, error) {
		ops := map[devicekit.Capability]device.Operation{}
		ops[devicekit.AudioDescribe] = device.Operation{Invoke: func(ctx context.Context, a devicekit.Action) (devicekit.Result, error) {
			if err := device.Empty(a.Input); err != nil {
				return devicekit.Result{}, err
			}
			endpoints, err := listAudioEndpoints(ctx, o.open)
			if err != nil {
				return devicekit.Result{}, err
			}
			return device.Result(map[string]any{"backend": o.Package, "systemSource": o.SystemSource, "microphoneSource": o.MicrophoneSource, "playbackSource": o.PlaybackSource, "encodings": []string{"pcm", "pcmu"}, "endpoints": endpoints})
		}}
		for cap, source := range enabled {
			ops[cap] = device.Operation{Channel: func(ctx context.Context, a devicekit.Action, l devicekit.ChannelLimits) (io.ReadWriteCloser, error) {
				var in struct {
					Encoding string `json:"encoding"`
				}
				if err := device.Decode(a.Input, &in); err != nil {
					return nil, err
				}
				if in.Encoding != "" && in.Encoding != "pcm" && in.Encoding != "pcmu" {
					return nil, errors.New("unsupported native audio encoding")
				}
				read := source.direction == "capture"
				if read && l.WriteBytes != 0 || !read && l.ReadBytes != 0 {
					return nil, devicekit.ErrNotGranted
				}
				var converter string
				if in.Encoding == "pcmu" {
					var err error
					if converter, err = exec.LookPath("ffmpeg"); err != nil {
						return nil, errors.New("pcmu native audio requires ffmpeg")
					}
				}
				channel, err := openAudioChannel(ctx, o.open, source.endpoint, source.direction)
				if err != nil || converter == "" {
					return channel, err
				}
				return convertAudio(channel, converter, read)
			}}
		}
		return device.Binding{Operations: ops}, nil
	}}, nil
}

func listAudioEndpoints(ctx context.Context, open guestOpener) ([]audioEndpoint, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	guest, err := open(ctx, extguest.Launch{Timeout: 5 * time.Second})
	if err != nil {
		return nil, err
	}
	defer closeGuest(guest)
	var listed struct {
		Endpoints []audioEndpoint `json:"endpoints"`
	}
	if err := guest.Call(ctx, "list", struct{}{}, &listed); err != nil {
		return nil, err
	}
	return listed.Endpoints, nil
}

// audioChannel carries PCM for one approved endpoint. Its guest process belongs
// to the channel, so closing the channel releases the native device.
type audioChannel struct {
	life      context.Context
	cancel    context.CancelFunc
	guest     extGuest
	endpoint  string
	direction string

	mu      sync.Mutex
	session string
	pending []byte // captured bytes not read yet, or played bytes short of a frame
	once    sync.Once
	err     error
}

func openAudioChannel(ctx context.Context, open guestOpener, endpoint, direction string) (*audioChannel, error) {
	life, cancel := context.WithCancel(ctx)
	guest, err := open(ctx, extguest.Launch{Timeout: 5 * time.Second, AfterRevoke: []string{"stop"}, Reverse: &plugin.ReverseOptions{
		Authorize: func(_ context.Context, request plugin.Request) error {
			if request.Contract != audioGrantContract || request.Operation != "authorize" {
				return plugin.ErrDenied
			}
			return nil
		},
		// The guest asks before it opens the endpoint and before every packet.
		Handle: func(_ context.Context, request plugin.Request) (json.RawMessage, error) {
			var asked struct {
				EndpointID string `json:"endpoint_id"`
				Direction  string `json:"direction"`
			}
			if err := json.Unmarshal(request.Payload, &asked); err != nil {
				return nil, err
			}
			return json.Marshal(map[string]bool{"allowed": life.Err() == nil && asked.EndpointID == endpoint && asked.Direction == direction})
		},
	}})
	if err != nil {
		cancel()
		return nil, err
	}
	c := &audioChannel{life: life, cancel: cancel, guest: guest, endpoint: endpoint, direction: direction}
	if err := c.start(); err != nil {
		_ = c.Close()
		return nil, err
	}
	context.AfterFunc(life, func() { _ = c.Close() })
	return c, nil
}

func (c *audioChannel) start() error {
	var opened struct {
		SessionID string `json:"session_id"`
		Format    struct {
			Encoding   string `json:"encoding"`
			SampleRate int    `json:"sample_rate"`
			Channels   int    `json:"channels"`
		} `json:"format"`
	}
	if err := c.guest.Call(c.life, "open_"+c.direction, map[string]any{
		"endpoint_id": c.endpoint, "max_packet_bytes": audioPacketBytes, "max_duration_ms": audioSessionMS,
	}, &opened); err != nil {
		return err
	}
	if opened.SessionID == "" || opened.Format.Encoding != "pcm_s16le" || opened.Format.SampleRate != 48000 || opened.Format.Channels != 2 {
		return errors.New("audio package returned an unsupported session")
	}
	c.session = opened.SessionID
	return nil
}

// transfer moves one packet. A session ends after five minutes, or after two
// seconds without a transfer when the peer stalls; the channel outlives both,
// so an ended session is opened again once before the transfer fails.
func (c *audioChannel) transfer(operation string, request map[string]any, result any) error {
	for renewed := false; ; renewed = true {
		if c.life.Err() != nil {
			return devicekit.ErrClosed
		}
		request["session_id"] = c.session
		err := c.guest.Call(c.life, operation, request, result)
		if c.life.Err() != nil {
			return devicekit.ErrClosed
		}
		if renewed || !hasCode(err, "not_found") {
			return err
		}
		if err := c.start(); err != nil {
			return err
		}
	}
}

func (c *audioChannel) wait() error {
	select {
	case <-c.life.Done():
		return devicekit.ErrClosed
	case <-time.After(audioPoll):
		return nil
	}
}

func (c *audioChannel) Read(b []byte) (int, error) {
	if c.direction != "capture" {
		return 0, devicekit.ErrNotGranted
	}
	if len(b) == 0 {
		return 0, nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for len(c.pending) == 0 {
		var packet struct {
			PCM []byte `json:"pcm_base64"`
		}
		if err := c.transfer("read", map[string]any{}, &packet); err != nil {
			return 0, err
		}
		if len(packet.PCM) > audioPacketBytes || len(packet.PCM)%audioFrameBytes != 0 {
			return 0, errors.New("audio package returned an invalid packet")
		}
		if c.pending = packet.PCM; len(c.pending) == 0 {
			if err := c.wait(); err != nil {
				return 0, err
			}
		}
	}
	n := copy(b, c.pending)
	c.pending = c.pending[n:]
	return n, nil
}

func (c *audioChannel) Write(b []byte) (int, error) {
	if c.direction != "playback" {
		return 0, devicekit.ErrNotGranted
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	written := 0
	for written < len(b) {
		take := min(len(b)-written, audioPacketBytes-len(c.pending))
		packet := append(append([]byte(nil), c.pending...), b[written:written+take]...)
		whole := len(packet) / audioFrameBytes * audioFrameBytes
		if whole > 0 {
			err := c.transfer("write", map[string]any{"pcm_base64": packet[:whole]}, nil)
			if hasCode(err, "busy") { // The output queue is full, so the writer waits for it.
				if err := c.wait(); err != nil {
					return written, err
				}
				continue
			}
			if err != nil {
				return written, err
			}
		}
		c.pending = packet[whole:]
		written += take
	}
	return written, nil
}

func (c *audioChannel) Close() error {
	c.once.Do(func() {
		c.cancel()
		c.err = closeGuest(c.guest)
	})
	return c.err
}

// convertedAudio runs ffmpeg between the peer's 8 kHz mono PCMU and the
// endpoint's PCM. Both belong to the channel.
type convertedAudio struct {
	pcm    *audioChannel
	cancel context.CancelFunc
	output io.ReadCloser
	input  io.WriteCloser
	done   chan struct{}
	once   sync.Once
}

func convertAudio(pcm *audioChannel, converter string, read bool) (io.ReadWriteCloser, error) {
	life, cancel := context.WithCancel(pcm.life)
	native := []string{"-f", "s16le", "-ar", "48000", "-ac", "2"}
	wire := []string{"-f", "mulaw", "-ar", "8000", "-ac", "1"}
	from, to := native, wire
	if !read {
		from, to = wire, native
	}
	args := []string{"-hide_banner", "-loglevel", "error", "-nostdin", "-probesize", "32", "-analyzeduration", "0"}
	args = append(append(args, from...), "-i", "pipe:0")
	args = append(append(args, to...), "-flush_packets", "1", "pipe:1")
	cmd := exec.CommandContext(life, converter, args...)
	cmd.WaitDelay = time.Second
	c := &convertedAudio{pcm: pcm, cancel: cancel, done: make(chan struct{})}
	var err error
	if read {
		cmd.Stdin = pcm
		c.output, err = cmd.StdoutPipe()
	} else {
		cmd.Stdout = pcm
		c.input, err = cmd.StdinPipe()
	}
	if err == nil {
		err = cmd.Start()
	}
	if err != nil {
		cancel()
		_ = pcm.Close()
		return nil, errors.New("native audio conversion could not start")
	}
	go func() {
		defer close(c.done)
		if read { // Wait closes the output, so drain it only once the guest ends.
			<-life.Done()
		}
		_ = cmd.Wait()
		cancel()
		_ = pcm.Close()
	}()
	return c, nil
}

func (c *convertedAudio) Read(b []byte) (int, error) {
	if c.output == nil {
		return 0, devicekit.ErrNotGranted
	}
	return c.output.Read(b)
}

func (c *convertedAudio) Write(b []byte) (int, error) {
	if c.input == nil {
		return 0, devicekit.ErrNotGranted
	}
	return c.input.Write(b)
}

func (c *convertedAudio) Close() error {
	c.once.Do(func() {
		if c.input != nil {
			_ = c.input.Close()
		}
		c.cancel()
		_ = c.pcm.Close()
		<-c.done
	})
	return nil
}
