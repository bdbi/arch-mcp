package install

import (
	"context"
	"crypto/rand"
	"fmt"
	"time"

	"github.com/godbus/dbus/v5"
)

const (
	polkitName = "org.freedesktop.PolicyKit1"
	polkitPath = dbus.ObjectPath("/org/freedesktop/PolicyKit1/Authority")
	actionID   = "org.archmcp.install.official"
	aurAction  = "org.archmcp.install.aur"

	noInteraction        uint32 = 0
	allowUserInteraction uint32 = 1
)

type polkitSubject struct {
	Kind    string
	Details map[string]dbus.Variant
}

type polkitDecision struct {
	Authorized bool
	Challenge  bool
	Details    map[string]string
}

type Polkit struct{ authority dbus.BusObject }

func NewPolkit(conn *dbus.Conn) Polkit {
	return Polkit{authority: conn.Object(polkitName, polkitPath)}
}

func (polkit Polkit) Authorize(ctx context.Context, sender string, target Package) error {
	return polkit.checkAuthorization(ctx, sender, actionID, allowUserInteraction,
		fmt.Sprintf("Install %s %s from %s?", target.Name, target.Version, target.Repository))
}

func (polkit Polkit) AuthorizeArtifact(ctx context.Context, sender string, target Package, digest string) error {
	return polkit.checkAuthorization(ctx, sender, aurAction, allowUserInteraction,
		fmt.Sprintf("Install local AUR package %s %s? SHA-256: %s", target.Name, target.Version, digest))
}

func (polkit Polkit) Check(ctx context.Context, sender string, target Package) error {
	return polkit.checkAuthorization(ctx, sender, aurAction, noInteraction,
		fmt.Sprintf("Install local AUR package %s?", target.Name))
}

func (polkit Polkit) checkAuthorization(ctx context.Context, sender, action string, flags uint32, message string) error {
	subject := polkitSubject{Kind: "system-bus-name", Details: map[string]dbus.Variant{"name": dbus.MakeVariant(sender)}}
	cancelID := rand.Text()
	var decision polkitDecision
	err := polkit.authority.CallWithContext(ctx, polkitName+".Authority.CheckAuthorization", 0,
		subject, action, map[string]string{"polkit.message": message}, flags, cancelID).Store(&decision)
	if ctx.Err() != nil {
		cancelCtx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		polkit.authority.CallWithContext(cancelCtx, polkitName+".Authority.CancelCheckAuthorization", 0, cancelID)
		return ctx.Err()
	}
	if err != nil {
		return errNotAuthorized
	}
	// Only the AUR preflight may proceed while authentication is still needed.
	if decision.Challenge && flags == noInteraction {
		return nil
	}
	if !decision.Authorized || decision.Challenge {
		return errNotAuthorized
	}
	return nil
}
