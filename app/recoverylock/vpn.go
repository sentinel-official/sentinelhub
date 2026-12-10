package recoverylock

import (
	sdk "github.com/cosmos/cosmos-sdk/types"

	status "github.com/sentinel-official/sentinelhub/v12/types/v1"
	lease "github.com/sentinel-official/sentinelhub/v12/x/lease/types/v1"
	node "github.com/sentinel-official/sentinelhub/v12/x/node/types/v3"
	plan "github.com/sentinel-official/sentinelhub/v12/x/plan/types/v3"
	session "github.com/sentinel-official/sentinelhub/v12/x/session/types/v3"
	subscription "github.com/sentinel-official/sentinelhub/v12/x/subscription/types/v3"
)

type beginBlockKey struct{}

// BeginBlockContext records protocol dispatch for existing obligations and expiries.
func BeginBlockContext(ctx sdk.Context) sdk.Context {
	return ctx.WithValue(beginBlockKey{}, true)
}

func protocolVPN(ctx sdk.Context, msg sdk.Msg) bool {
	protocol, _ := ctx.Value(beginBlockKey{}).(bool)
	if !protocol {
		return false
	}

	switch m := msg.(type) {
	case *lease.MsgEndLeaseRequest, *session.MsgCancelSessionRequest,
		*subscription.MsgCancelSubscriptionRequest, *plan.MsgUnlinkNodeRequest:
		return true
	case *node.MsgUpdateNodeStatusRequest:
		return m.Status == status.StatusInactive
	default:
		return false
	}
}

type SessionReader interface {
	GetSession(ctx sdk.Context, id uint64) (session.Session, bool)
}

type SubscriptionReader interface {
	GetSubscription(ctx sdk.Context, id uint64) (subscription.Subscription, bool)
}

func (l *Lock) SetVPN(sessions SessionReader, subscriptions SubscriptionReader) {
	l.sessions = sessions
	l.subscriptions = subscriptions
}

func (l *Lock) checkVPNOwner(ctx sdk.Context, msg sdk.Msg) error {
	switch m := msg.(type) {
	case *session.MsgUpdateSessionRequest:
		if l.sessions != nil {
			item, found := l.sessions.GetSession(ctx, m.ID)
			if found && l.listedAccount(item.GetAccAddress()) {
				return errLocked
			}
		}
	case *subscription.MsgStartSessionRequest:
		if l.subscriptions != nil {
			item, found := l.subscriptions.GetSubscription(ctx, m.ID)
			if found && l.listedAccount(item.AccAddress) {
				return errLocked
			}
		}
	}

	return nil
}

func (l *Lock) listedAccount(address string) bool {
	decoded, err := account(address)

	return err == nil && l.config.contains(decoded)
}
