package recoverylock

import (
	"bytes"

	"cosmossdk.io/errors"

	wasm "github.com/CosmWasm/wasmd/x/wasm/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/x/authz"
	bank "github.com/cosmos/cosmos-sdk/x/bank/types"
	distr "github.com/cosmos/cosmos-sdk/x/distribution/types"
	nft "github.com/cosmos/cosmos-sdk/x/nft"
	staking "github.com/cosmos/cosmos-sdk/x/staking/types"
)

var errLocked = errors.Register("recoverylock", 1, "recovery lock refused message")

type WithdrawReader interface {
	GetDelegatorWithdrawAddr(ctx sdk.Context, owner sdk.AccAddress) sdk.AccAddress
}

type Lock struct {
	config        *Config
	lastHeight    func() int64
	distribution  WithdrawReader
	wasm          WasmReader
	sessions      SessionReader
	subscriptions SubscriptionReader
	groups        GroupReader
}

func New(config *Config, lastHeight func() int64) *Lock {
	return &Lock{config: config, lastHeight: lastHeight}
}

func (l *Lock) SetDistribution(reader WithdrawReader) { l.distribution = reader }
func (l *Lock) SetWasm(reader WasmReader)             { l.wasm = reader }

// Authenticate records the exact top-level message objects after ante succeeds.
func (l *Lock) Authenticate(next sdk.AnteHandler) sdk.AnteHandler {
	return func(ctx sdk.Context, tx sdk.Tx, simulate bool) (sdk.Context, error) {
		result, err := next(ctx, tx, simulate)
		if err == nil && l.active(result) {
			msgs := tx.GetMsgs()
			for _, msg := range msgs {
				if err := l.checkContractSpend(result, msg, true); err != nil {
					return result, err
				}
			}

			result = result.WithValue(directKey{}, msgs)
		}

		return result, err
	}
}

func (l *Lock) active(ctx sdk.Context) bool {
	c := l.config
	if ctx.ChainID() != ChainID || c.height == 0 || c.expiry == 0 {
		return false
	}

	height := ctx.BlockHeight()
	if ctx.IsCheckTx() || ctx.IsReCheckTx() {
		if height == 0 {
			height = l.lastHeight()
		}

		height++
	}

	return height >= c.height && (ctx.BlockTime().IsZero() || ctx.BlockTime().Unix() < c.expiry)
}

func (l *Lock) safeWithdraw(ctx sdk.Context, owner sdk.AccAddress) bool {
	to := l.distribution.GetDelegatorWithdrawAddr(ctx, owner)

	return bytes.Equal(owner, to) || bytes.Equal(l.config.recovery, to)
}

func (l *Lock) recoveryAddress(address string) bool {
	to, err := account(address)

	return err == nil && bytes.Equal(l.config.recovery, to)
}

func (l *Lock) allowed(ctx sdk.Context, msg sdk.Msg, owner sdk.AccAddress) bool {
	switch m := msg.(type) {
	case *bank.MsgSend:
		return l.recoveryAddress(m.ToAddress)
	case *bank.MsgMultiSend:
		for _, output := range m.Outputs {
			if !l.recoveryAddress(output.Address) {
				return false
			}
		}

		return len(m.Outputs) > 0
	case *wasm.MsgExecuteContract:
		return l.contractExit(ctx, m)
	case *nft.MsgSend:
		return l.recoveryAddress(m.Receiver)
	case *staking.MsgUndelegate, *distr.MsgWithdrawDelegatorReward, *distr.MsgWithdrawValidatorCommission:
		return l.safeWithdraw(ctx, owner)
	case *distr.MsgSetWithdrawAddress:
		to, err := account(m.WithdrawAddress)

		return err == nil && (bytes.Equal(owner, to) || bytes.Equal(l.config.recovery, to))
	case *authz.MsgRevoke:
		granter, err := account(m.Granter)

		return err == nil && bytes.Equal(owner, granter)
	default:
		return false
	}
}

func (l *Lock) check(ctx sdk.Context, msg sdk.Msg, direct bool) (bool, error) {
	listed := false

	for _, signer := range msg.GetSigners() {
		if l.config.contains(signer) {
			listed = true
			if !direct || !l.allowed(ctx, msg, signer) {
				return true, errLocked
			}
		}
	}

	if err := l.checkVPNOwner(ctx, msg); err != nil {
		return listed, err
	}

	return listed, nil
}

func (l *Lock) checkAnte(ctx sdk.Context, msg sdk.Msg, direct bool) (bool, error) {
	listed, err := l.check(ctx, msg, direct)
	if err != nil {
		return listed, err
	}

	if err := l.checkGroup(ctx, msg); err != nil {
		return listed, err
	}

	if err := l.checkContractSpend(ctx, msg, false); err != nil {
		return listed, err
	}

	if exec, ok := msg.(*authz.MsgExec); ok {
		msgs, err := exec.GetMessages()
		if err != nil {
			return listed, errors.Wrap(err, "decode authorization messages")
		}

		for _, inner := range msgs {
			if inner.ValidateBasic() != nil {
				continue
			}

			if _, err := l.checkAnte(ctx, inner, false); err != nil {
				return listed, err
			}
		}
	}

	return listed, nil
}

type directKey struct{}

// preFee implements the ante policy before fee deduction.
func (l *Lock) preFee(ctx sdk.Context, tx sdk.Tx, simulate bool, next sdk.AnteHandler) (sdk.Context, error) {
	if !l.active(ctx) {
		return next(ctx, tx, simulate)
	}

	fee, ok := tx.(sdk.FeeTx)
	if !ok {
		return ctx, errLocked
	}

	payer := fee.FeePayer()

	granter := fee.FeeGranter()
	if l.config.contains(payer) || l.config.contains(granter) {
		return ctx, errLocked
	}

	msgs := tx.GetMsgs()

	var sponsored bool

	for _, msg := range msgs {
		listed, err := l.checkAnte(ctx, msg, true)
		if err != nil {
			return ctx, err
		}

		if listed {
			sponsored = true

			if _, set := msg.(*distr.MsgSetWithdrawAddress); set && len(msgs) != 1 {
				return ctx, errLocked
			}
		}
	}

	if sponsored {
		if len(granter) != 0 || !l.config.payer(payer) || !fee.GetFee().AmountOf("udvpn").IsPositive() {
			return ctx, errLocked
		}
	}

	return next(ctx, tx, simulate)
}

type Ante struct{ Lock *Lock }

func (a Ante) AnteHandle(ctx sdk.Context, tx sdk.Tx, simulate bool, next sdk.AnteHandler) (sdk.Context, error) {
	return a.Lock.preFee(ctx, tx, simulate, next)
}
