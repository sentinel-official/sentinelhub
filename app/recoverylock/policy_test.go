package recoverylock //nolint:testpackage // Tests exercise internal consensus rules.

import (
	"testing"
	"time"

	wasm "github.com/CosmWasm/wasmd/x/wasm/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	vesting "github.com/cosmos/cosmos-sdk/x/auth/vesting/types"
	bank "github.com/cosmos/cosmos-sdk/x/bank/types"
	crisis "github.com/cosmos/cosmos-sdk/x/crisis/types"
	distr "github.com/cosmos/cosmos-sdk/x/distribution/types"
	"github.com/cosmos/cosmos-sdk/x/feegrant"
	gov "github.com/cosmos/cosmos-sdk/x/gov/types/v1"
	"github.com/cosmos/cosmos-sdk/x/group"
	"github.com/cosmos/cosmos-sdk/x/nft"
	staking "github.com/cosmos/cosmos-sdk/x/staking/types"
	ica "github.com/cosmos/ibc-go/v7/modules/apps/27-interchain-accounts/controller/types"
	ibcfee "github.com/cosmos/ibc-go/v7/modules/apps/29-fee/types"
	transfer "github.com/cosmos/ibc-go/v7/modules/apps/transfer/types"
	"github.com/stretchr/testify/require"

	sentinel "github.com/sentinel-official/sentinelhub/v12/types"
	lease "github.com/sentinel-official/sentinelhub/v12/x/lease/types/v1"
	node "github.com/sentinel-official/sentinelhub/v12/x/node/types/v3"
	plan "github.com/sentinel-official/sentinelhub/v12/x/plan/types/v3"
	provider "github.com/sentinel-official/sentinelhub/v12/x/provider/types/v3"
	session "github.com/sentinel-official/sentinelhub/v12/x/session/types/v3"
	subscription "github.com/sentinel-official/sentinelhub/v12/x/subscription/types/v3"
)

func TestRecoveryLockRefusedSigners(t *testing.T) {
	t.Parallel()
	wallet, walletID := testAddress(t, 1)
	recipient, _ := testAddress(t, 2)
	lock := New(&Config{listed: map[string]struct{}{string(walletID): {}}}, nil)
	prov := sentinel.ProvAddress(walletID).String()
	nodeAddress := sentinel.NodeAddress(walletID).String()

	messages := []sdk.Msg{
		&bank.MsgSend{FromAddress: wallet, ToAddress: recipient},
		&bank.MsgMultiSend{Inputs: []bank.Input{{Address: wallet}}, Outputs: []bank.Output{{Address: recipient}}},
		&feegrant.MsgGrantAllowance{Granter: wallet, Grantee: recipient},
		&staking.MsgDelegate{DelegatorAddress: wallet},
		&staking.MsgBeginRedelegate{DelegatorAddress: wallet},
		&staking.MsgCancelUnbondingDelegation{DelegatorAddress: wallet},
		&distr.MsgFundCommunityPool{Depositor: wallet},
		&crisis.MsgVerifyInvariant{Sender: wallet},
		&vesting.MsgCreateVestingAccount{FromAddress: wallet},
		&gov.MsgSubmitProposal{Proposer: wallet},
		&gov.MsgDeposit{Depositor: wallet},
		&group.MsgVote{Voter: wallet},
		&nft.MsgSend{Sender: wallet, Receiver: recipient},
		&transfer.MsgTransfer{Sender: wallet},
		&ibcfee.MsgPayPacketFeeAsync{PacketFee: ibcfee.PacketFee{RefundAddress: wallet}},
		&ica.MsgRegisterInterchainAccount{Owner: wallet},
		&wasm.MsgExecuteContract{Sender: wallet},
		&wasm.MsgMigrateContract{Sender: wallet},
		&node.MsgRegisterNodeRequest{From: wallet},
		&provider.MsgRegisterProviderRequest{From: wallet},
		&plan.MsgCreatePlanRequest{From: prov},
		&lease.MsgStartLeaseRequest{From: prov},
		&lease.MsgRenewLeaseRequest{From: prov},
		&session.MsgUpdateSessionRequest{From: nodeAddress},
		&subscription.MsgStartSubscriptionRequest{From: wallet},
		&subscription.MsgShareSubscriptionRequest{From: wallet},
		&subscription.MsgRenewSubscriptionRequest{From: wallet},
	}
	for _, msg := range messages {
		listed, err := lock.check(sdk.Context{}, msg, true)
		require.True(t, listed, sdk.MsgTypeURL(msg))
		require.ErrorIs(t, err, errLocked, sdk.MsgTypeURL(msg))
	}
}

type withdrawFixture struct {
	to sdk.AccAddress
}

func (w *withdrawFixture) GetDelegatorWithdrawAddr(_ sdk.Context, owner sdk.AccAddress) sdk.AccAddress {
	if w.to == nil {
		return owner
	}

	return w.to
}

func (w *withdrawFixture) DeleteDelegatorWithdrawAddr(sdk.Context, sdk.AccAddress, sdk.AccAddress) {
	w.to = nil
}

func TestRecoveryLockDistributionRecipient(t *testing.T) {
	t.Parallel()
	wallet, owner := testAddress(t, 1)
	recovery, recipient := testAddress(t, 2)
	ordinary, other := testAddress(t, 3)
	lock := New(&Config{height: 5, expiry: 100, recovery: recipient, listed: map[string]struct{}{string(owner): {}}}, nil)
	store := &withdrawFixture{to: other}
	lock.SetDistribution(store)

	ctx := sdk.Context{}.WithChainID(ChainID).WithBlockHeight(5).WithBlockTime(time.Unix(99, 0))

	undelegate := &staking.MsgUndelegate{DelegatorAddress: wallet}
	_, err := lock.check(ctx, undelegate, true)
	require.ErrorIs(t, err, errLocked)

	for _, target := range []string{wallet, recovery} {
		_, err = lock.check(ctx, &distr.MsgSetWithdrawAddress{DelegatorAddress: wallet, WithdrawAddress: target}, true)
		require.NoError(t, err)
	}

	_, err = lock.check(ctx, &distr.MsgSetWithdrawAddress{DelegatorAddress: wallet, WithdrawAddress: ordinary}, true)
	require.ErrorIs(t, err, errLocked)

	hook := DistributionHooks{Lock: lock, Store: store}
	hook.protect(ctx, other)
	require.Equal(t, sdk.AccAddress(other), store.to)
	hook.protect(ctx.WithBlockTime(time.Unix(100, 0)), owner)
	require.Equal(t, sdk.AccAddress(other), store.to)
	hook.protect(ctx, owner)
	require.Nil(t, store.to)

	_, err = lock.check(ctx, undelegate, true)
	require.NoError(t, err)
	_, err = lock.check(ctx, undelegate, false)
	require.ErrorIs(t, err, errLocked)
}
