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
	return polkit.authorize(ctx, sender, actionID, fmt.Sprintf("Install %s %s from %s?", target.Name, target.Version, target.Repository))
}

func (polkit Polkit) AuthorizeArtifact(ctx context.Context, sender string, target Package, digest string) error {
	return polkit.authorize(ctx, sender, aurAction,
		fmt.Sprintf("Install local AUR package %s %s? SHA-256: %s", target.Name, target.Version, digest))
}

func (polkit Polkit) Check(ctx context.Context, sender string, target Package) error {
	return polkit.challenge(ctx, sender, aurAction, fmt.Sprintf("Install local AUR package %s?", target.Name))
}

func (polkit Polkit) challenge(ctx context.Context, sender, action, message string) error {
	subject := polkitSubject{Kind: "system-bus-name", Details: map[string]dbus.Variant{"name": dbus.MakeVariant(sender)}}
	var decision polkitDecision
	err := polkit.authority.CallWithContext(ctx, polkitName+".Authority.CheckAuthorization", 0,
		subject, action, map[string]string{"polkit.message": message}, uint32(0), rand.Text()).Store(&decision)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil || decision.Authorized || !decision.Challenge || retainedAuthorization(decision) {
		return errNotAuthorized
	}
	return nil
}

func (polkit Polkit) authorize(ctx context.Context, sender, action, message string) error {
	if err := polkit.challenge(ctx, sender, action, message); err != nil {
		return err
	}
	subject := polkitSubject{Kind: "system-bus-name", Details: map[string]dbus.Variant{"name": dbus.MakeVariant(sender)}}
	cancelID := rand.Text()
	var decision polkitDecision
	err := polkit.authority.CallWithContext(ctx, polkitName+".Authority.CheckAuthorization", 0,
		subject, action, map[string]string{"polkit.message": message}, uint32(1), cancelID).Store(&decision)
	if ctx.Err() != nil {
		cancelCtx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		polkit.authority.CallWithContext(cancelCtx, polkitName+".Authority.CancelCheckAuthorization", 0, cancelID)
		return ctx.Err()
	}
	if err != nil || !decision.Authorized || decision.Challenge || retainedAuthorization(decision) {
		return errNotAuthorized
	}
	return nil
}

func retainedAuthorization(decision polkitDecision) bool {
	return decision.Details["polkit.temporary_authorization_id"] != "" ||
		decision.Details["polkit.retains_authorization_after_challenge"] != ""
}
