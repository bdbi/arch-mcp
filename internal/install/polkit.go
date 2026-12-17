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
	subject := polkitSubject{Kind: "system-bus-name", Details: map[string]dbus.Variant{"name": dbus.MakeVariant(sender)}}
	details := map[string]string{"polkit.message": fmt.Sprintf("Install %s %s from %s?", target.Name, target.Version, target.Repository)}
	cancelID := rand.Text()
	var decision polkitDecision
	err := polkit.authority.CallWithContext(ctx, polkitName+".Authority.CheckAuthorization", 0,
		subject, actionID, details, uint32(0), cancelID).Store(&decision)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil || decision.Authorized || !decision.Challenge || retainedAuthorization(decision) {
		return errNotAuthorized
	}
	decision = polkitDecision{}
	err = polkit.authority.CallWithContext(ctx, polkitName+".Authority.CheckAuthorization", 0,
		subject, actionID, details, uint32(1), cancelID).Store(&decision)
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
