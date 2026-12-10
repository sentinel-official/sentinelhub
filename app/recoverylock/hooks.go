package recoverylock

import (
	sdk "github.com/cosmos/cosmos-sdk/types"
	staking "github.com/cosmos/cosmos-sdk/x/staking/types"
)

type WithdrawStore interface {
	WithdrawReader
	DeleteDelegatorWithdrawAddr(ctx sdk.Context, owner, recipient sdk.AccAddress)
}

type DistributionHooks struct {
	staking.StakingHooks

	Lock  *Lock
	Store WithdrawStore
}

func (h DistributionHooks) BeforeDelegationSharesModified(ctx sdk.Context, owner sdk.AccAddress, val sdk.ValAddress) error {
	h.protect(ctx, owner)

	return h.StakingHooks.BeforeDelegationSharesModified(ctx, owner, val) //nolint:wrapcheck // Preserve the distribution hook result.
}

func (h DistributionHooks) AfterValidatorRemoved(ctx sdk.Context, cons sdk.ConsAddress, val sdk.ValAddress) error {
	h.protect(ctx, sdk.AccAddress(val))

	return h.StakingHooks.AfterValidatorRemoved(ctx, cons, val) //nolint:wrapcheck // Preserve the distribution hook result.
}

func (h DistributionHooks) protect(ctx sdk.Context, owner sdk.AccAddress) {
	if h.Lock.active(ctx) && h.Lock.config.contains(owner) && !h.Lock.safeWithdraw(ctx, owner) {
		h.Store.DeleteDelegatorWithdrawAddr(ctx, owner, h.Store.GetDelegatorWithdrawAddr(ctx, owner))
	}
}
