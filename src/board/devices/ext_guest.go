package devices

import (
	"context"
	"errors"
	"time"

	"cymonkey/src/board/extguest"

	"github.com/webong/ext/pkg/ext-go/engine/plugin"
)

// extGuest is one running guest of an installed Ext package.
type extGuest interface {
	Call(ctx context.Context, operation string, request, result any) error
	Done() <-chan struct{}
	Close(context.Context) error
}

// guestOpener starts a guest. Tests replace it.
type guestOpener func(context.Context, extguest.Launch) (extGuest, error)

// openInstalled starts a guest of the named package, which must be installed
// and trusted in the host's Ext home.
func openInstalled(selection extguest.Selection) guestOpener {
	return func(ctx context.Context, launch extguest.Launch) (extGuest, error) {
		reviewed, err := extguest.Review(ctx, selection)
		if err != nil {
			return nil, err
		}
		return reviewed.Open(ctx, launch)
	}
}

// checkInstalled reports an unusable package when the host loads its
// configuration rather than at the first remote action.
func checkInstalled(selection extguest.Selection) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	reviewed, err := extguest.Review(ctx, selection)
	if err != nil {
		return err
	}
	return reviewed.Resolve()
}

func closeGuest(guest extGuest) error {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	return guest.Close(ctx)
}

func ended(guest extGuest) bool {
	select {
	case <-guest.Done():
		return true
	default:
		return false
	}
}

func hasCode(err error, code string) bool {
	var remote *plugin.RemoteError
	return errors.As(err, &remote) && remote.Code == code
}
