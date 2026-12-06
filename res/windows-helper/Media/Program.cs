using NAudio.CoreAudioApi;
using NAudio.Wave;
using Cymonkey.Windows.Media;
using Webong.Ext.System.Windows;

// Process protocol: capture emits a streaming WAV; playback consumes PCM16
// stereo 48 kHz. The Board parent owns this process and the format converter.
internal static class Program
{
    private static int Main(string[] args)
    {
        if (args is ["window-surface-v1"]) return WindowSurfaceCommand.Run();
        if (args is ["window-surface-v1", "probe"])
        {
            if (!OperatingSystem.IsWindowsVersionAtLeast(10, 0, 15063)) return 2;
            Console.Write("window-surface-v1");
            return 0;
        }
        try
        {
            if (args.Length == 2 && args[0] == "pointer-session") { NativePointer.Session(args[1]); return 0; }
            if (args.Length == 3 && args[0] == "pointer") { NativePointer.Perform(args[1], args[2]); return 0; }
            if (args.Length != 2) throw new ArgumentException("Expected mode and source");
            var mode = args[0];
            var source = args[1];
            if (mode == "describe")
            {
                var endpoints = SystemAudio.Endpoints();
                Console.Write(System.Text.Json.JsonSerializer.Serialize(new {
                    platform = "windows", systemCapture = "checked-on-open", microphone = "checked-on-open", playback = "checked-on-open",
                    systemSources = endpoints.Where(e => e.Direction == AudioEndpointDirection.Playback).Select(e => e.Id),
                    microphoneSources = endpoints.Where(e => e.Direction == AudioEndpointDirection.Capture).Select(e => e.Id),
                    playbackSources = endpoints.Where(e => e.Direction == AudioEndpointDirection.Playback).Select(e => e.Id)
                }));
                return 0;
            }
            if (mode != "capture-system" && mode != "capture-microphone" && mode != "playback")
                throw new ArgumentException("Unsupported audio mode");
            if (String.IsNullOrEmpty(source) || source == "default")
            {
                using var enumerator = new MMDeviceEnumerator();
                using var endpoint = enumerator.GetDefaultAudioEndpoint(mode == "capture-microphone" ? DataFlow.Capture : DataFlow.Render, Role.Console);
                source = endpoint.ID;
            }
            if (mode == "playback")
            {
                using var output = SystemAudio.Playback(source);
                using var input = Console.OpenStandardInput();
                var bytes = new byte[3840];
                var pending = 0;
                while (true)
                {
                    var n = input.Read(bytes, pending, bytes.Length - pending);
                    if (n == 0) { if (pending != 0) throw new IOException("Truncated PCM frame"); return 0; }
                    var total = pending + n;
                    var count = total / 4 * 4;
                    if (count > 0)
                    {
                        output.Write(bytes.AsSpan(0, count));
                        Thread.Sleep(TimeSpan.FromSeconds((double)count / 192000));
                    }
                    pending = total - count;
                    Array.Copy(bytes, count, bytes, 0, pending);
                }
            }
            using var capture = SystemAudio.Capture(source, mode == "capture-system",
                new AudioCaptureLimits(TimeSpan.FromHours(1), 1L << 30));
            using var stream = Console.OpenStandardOutput();
            using var done = new ManualResetEventSlim();
            var format = capture.Format;
            if (format.Encoding != WaveFormatEncoding.Pcm && format.Encoding != WaveFormatEncoding.IeeeFloat)
                throw new IOException("Unsupported native capture format");
            using (var header = new BinaryWriter(stream, System.Text.Encoding.ASCII, leaveOpen: true))
            {
                header.Write(System.Text.Encoding.ASCII.GetBytes("RIFF")); header.Write(UInt32.MaxValue);
                header.Write(System.Text.Encoding.ASCII.GetBytes("WAVEfmt ")); header.Write(16);
                header.Write((ushort)format.Encoding); header.Write((ushort)format.Channels);
                header.Write(format.SampleRate); header.Write(format.AverageBytesPerSecond);
                header.Write((ushort)format.BlockAlign); header.Write((ushort)format.BitsPerSample);
                header.Write(System.Text.Encoding.ASCII.GetBytes("data")); header.Write(UInt32.MaxValue);
            }
            Exception? failure = null;
            capture.Samples += bytes => stream.Write(bytes.Span);
            capture.Stopped += stop => {
                failure = stop.Error ?? (stop.Reason == "capture_failed" ? new IOException("Native capture failed") : null);
                done.Set();
            };
            capture.Start(); done.Wait();
            if (failure != null) throw failure;
            return 0;
        }
        catch (Exception error) { Console.Error.WriteLine($"Native audio unavailable: {error.Message}"); return 2; }
    }
}
