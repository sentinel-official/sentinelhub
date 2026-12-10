//go:build recoverylock_test

package integration_test

import (
	"encoding/json"
	"testing"
	"time"

	sdkmath "cosmossdk.io/math"
	tmdb "github.com/cometbft/cometbft-db"
	abci "github.com/cometbft/cometbft/abci/types"
	"github.com/cometbft/cometbft/libs/log"
	tmproto "github.com/cometbft/cometbft/proto/tendermint/types"
	"github.com/cosmos/cosmos-sdk/baseapp"
	clienttx "github.com/cosmos/cosmos-sdk/client/tx"
	"github.com/cosmos/cosmos-sdk/crypto/keys/ed25519"
	"github.com/cosmos/cosmos-sdk/crypto/keys/secp256k1"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/types/tx/signing"
	authsigning "github.com/cosmos/cosmos-sdk/x/auth/signing"
	auth "github.com/cosmos/cosmos-sdk/x/auth/types"
	"github.com/cosmos/cosmos-sdk/x/authz"
	"github.com/cosmos/cosmos-sdk/x/feegrant"
	bank "github.com/cosmos/cosmos-sdk/x/bank/types"
	distr "github.com/cosmos/cosmos-sdk/x/distribution/types"
	staking "github.com/cosmos/cosmos-sdk/x/staking/types"
	"github.com/stretchr/testify/require"

	"github.com/sentinel-official/sentinelhub/v12/app"
	"github.com/sentinel-official/sentinelhub/v12/app/recoverylock"
	sentinel "github.com/sentinel-official/sentinelhub/v12/types"
	base "github.com/sentinel-official/sentinelhub/v12/types/v1"
	plan "github.com/sentinel-official/sentinelhub/v12/x/plan/types/v3"
	subscription "github.com/sentinel-official/sentinelhub/v12/x/subscription/types/v3"
)

const denom = "udvpn"

type options map[string]any

func (o options) Get(key string) any { return o[key] }

type harness struct {
	app *app.App
	at time.Time
	wallet, payer, ordinary, recovery *secp256k1.PrivKey
}

func address(key *secp256k1.PrivKey) sdk.AccAddress {
	return sdk.AccAddress(key.PubKey().Address())
}

func newHarness(t *testing.T, activation int64) harness {
	t.Helper()

	h := harness{
		at: time.Unix(2_000_000_000, 0).UTC(),
		wallet: secp256k1.GenPrivKey(),
		payer: secp256k1.GenPrivKey(),
		ordinary: secp256k1.GenPrivKey(),
		recovery: secp256k1.GenPrivKey(),
	}
	manifest := recoverylock.TestManifest(activation, h.at.Add(time.Hour).Unix(),
		address(h.wallet), address(h.recovery), address(h.payer))
	appOptions := options{recoverylock.TestManifestOption: manifest}
	encoding := app.DefaultEncodingConfig()
	h.app = app.NewApp(appOptions, sentinel.Bech32PrefixAccAddr, tmdb.NewMemDB(), encoding,
		t.TempDir(), 0, true, log.NewNopLogger(), true, nil, "test", nil, nil, baseapp.SetChainID(recoverylock.ChainID))

	genesis := app.ModuleBasics.DefaultGenesis(encoding.Codec)
	accounts := make(auth.GenesisAccounts, 0, 4)
	bankGenesis := bank.DefaultGenesisState()

	for _, key := range []*secp256k1.PrivKey{h.wallet, h.payer, h.ordinary, h.recovery} {
		addr := address(key)
		accounts = append(accounts, auth.NewBaseAccount(addr, key.PubKey(), 0, 0))
		bankGenesis.Balances = append(bankGenesis.Balances, bank.Balance{
			Address: addr.String(), Coins: sdk.NewCoins(sdk.NewInt64Coin(denom, 10_000)),
		})
	}

	packed, err := auth.PackAccounts(accounts)
	require.NoError(t, err)

	authGenesis := auth.DefaultGenesisState()
	authGenesis.Accounts = packed
	genesis[auth.ModuleName] = encoding.Codec.MustMarshalJSON(authGenesis)

	stakeGenesis := staking.DefaultGenesisState()
	stakeGenesis.Params.BondDenom = denom
	op := sdk.ValAddress(address(h.ordinary))
	val, err := staking.NewValidator(op, ed25519.GenPrivKey().PubKey(), staking.Description{Moniker: "test"})
	require.NoError(t, err)

	val.Status = staking.Bonded
	val.Tokens = sdkmath.NewInt(2_000_000)
	val.DelegatorShares = sdkmath.LegacyNewDecFromInt(val.Tokens)
	stakeGenesis.Validators = []staking.Validator{val}
	stakeGenesis.Delegations = []staking.Delegation{
		staking.NewDelegation(address(h.ordinary), op, val.DelegatorShares.Sub(sdkmath.LegacyNewDec(100))),
		staking.NewDelegation(address(h.wallet), op, sdkmath.LegacyNewDec(100)),
	}
	bankGenesis.Balances = append(bankGenesis.Balances, bank.Balance{
		Address: auth.NewModuleAddress(staking.BondedPoolName).String(),
		Coins: sdk.NewCoins(sdk.NewCoin(denom, val.Tokens)),
	})
	genesis[staking.ModuleName] = encoding.Codec.MustMarshalJSON(stakeGenesis)
	genesis[bank.ModuleName] = encoding.Codec.MustMarshalJSON(bankGenesis)

	state, err := json.Marshal(genesis)
	require.NoError(t, err)

	init := h.app.InitChain(abci.RequestInitChain{
		ChainId: recoverylock.ChainID, Time: h.at, AppStateBytes: state, InitialHeight: 1,
	})
	require.Len(t, init.Validators, 1)
	h.begin(1, h.at)

	return h
}

func (h harness) begin(height int64, at time.Time) {
	h.app.BeginBlock(abci.RequestBeginBlock{Header: tmproto.Header{ChainID: recoverylock.ChainID, Height: height, Time: at}})
}

func (h harness) commit(t *testing.T, height int64) {
	t.Helper()
	h.app.EndBlock(abci.RequestEndBlock{Height: height})
	require.NotEmpty(t, h.app.Commit().Data)
}

func (h harness) signed(t *testing.T, msg sdk.Msg, feePayer *secp256k1.PrivKey, keys ...*secp256k1.PrivKey) []byte {
	t.Helper()

	return h.signedFee(t, msg, feePayer, nil, keys...)
}

func (h harness) signedFee(t *testing.T, msg sdk.Msg, feePayer *secp256k1.PrivKey, granter sdk.AccAddress, keys ...*secp256k1.PrivKey) []byte {
	t.Helper()

	builder := h.app.TxConfig.NewTxBuilder()
	require.NoError(t, builder.SetMsgs(msg))
	builder.SetGasLimit(300_000)
	builder.SetFeeAmount(sdk.NewCoins(sdk.NewInt64Coin(denom, 1)))

	if feePayer != nil {
		builder.SetFeePayer(address(feePayer))
	}

	if granter != nil {
		builder.SetFeeGranter(granter)
	}

	const mode = signing.SignMode_SIGN_MODE_DIRECT

	ctx := h.app.NewContext(false, tmproto.Header{})

	sigs := make([]signing.SignatureV2, len(keys))
	for i, key := range keys {
		account := h.app.AccountKeeper.GetAccount(ctx, address(key))
		sigs[i] = signing.SignatureV2{
			PubKey: key.PubKey(),
			Data: &signing.SingleSignatureData{SignMode: mode},
			Sequence: account.GetSequence(),
		}
	}

	require.NoError(t, builder.SetSignatures(sigs...))

	for i, key := range keys {
		account := h.app.AccountKeeper.GetAccount(ctx, address(key))
		data := authsigning.SignerData{ChainID: recoverylock.ChainID, AccountNumber: account.GetAccountNumber(), Sequence: account.GetSequence()}
		sig, err := clienttx.SignWithPrivKey(mode, data, builder, key, h.app.TxConfig, account.GetSequence())
		require.NoError(t, err)

		sigs[i] = sig
	}

	require.NoError(t, builder.SetSignatures(sigs...))
	data, err := h.app.TxConfig.TxEncoder()(builder.GetTx())
	require.NoError(t, err)

	return data
}

func (h harness) balance(addr sdk.AccAddress) int64 {
	ctx := h.app.NewContext(false, tmproto.Header{})

	return h.app.BankKeeper.GetBalance(ctx, addr, denom).Amount.Int64()
}

func (h harness) tx(t *testing.T, data []byte, success bool) {
	t.Helper()

	check := h.app.CheckTx(abci.RequestCheckTx{Tx: data})
	deliver := h.app.DeliverTx(abci.RequestDeliverTx{Tx: data})

	if success {
		require.Zero(t, check.Code, check.Log)
		require.Zero(t, deliver.Code, deliver.Log)
	} else {
		require.NotZero(t, check.Code)
		require.NotZero(t, deliver.Code)
		require.Contains(t, check.Log, "recovery lock")
		require.Contains(t, deliver.Log, "recovery lock")
	}
}

func TestRecoveryLockSignedBankAndRevoke(t *testing.T) {
	t.Parallel()

	h := newHarness(t, 2)
	ctx := h.app.NewContext(false, tmproto.Header{})
	sendType := sdk.MsgTypeURL(&bank.MsgSend{})
	require.NoError(t, h.app.AuthzKeeper.SaveGrant(ctx, address(h.ordinary), address(h.wallet), authz.NewGenericAuthorization(sendType), nil))
	require.NoError(t, h.app.FeeGrantKeeper.GrantAllowance(ctx, address(h.wallet), address(h.ordinary), &feegrant.BasicAllowance{}))
	h.commit(t, 1)
	h.begin(2, h.at.Add(time.Second))
	wallet, payer, ordinary, recovery := address(h.wallet), address(h.payer), address(h.ordinary), address(h.recovery)
	coins := sdk.NewCoins(sdk.NewInt64Coin(denom, 5))
	toRecovery := bank.NewMsgSend(wallet, recovery, coins)
	toOrdinary := bank.NewMsgSend(wallet, ordinary, coins)

	ctx = h.app.NewContext(false, tmproto.Header{})
	route := h.app.MsgServiceRouter().Handler(toRecovery)
	active := ctx.WithChainID(recoverylock.ChainID).WithBlockHeight(2).WithBlockTime(h.at.Add(time.Second))
	_, err := route(active, toRecovery)
	require.ErrorContains(t, err, "recovery lock")

	h.tx(t, h.signed(t, toRecovery, nil, h.wallet), false)
	h.tx(t, h.signed(t, toOrdinary, h.payer, h.wallet, h.payer), false)

	exec := authz.NewMsgExec(ordinary, []sdk.Msg{toOrdinary})
	h.tx(t, h.signed(t, &exec, nil, h.ordinary), false)
	nested := authz.NewMsgExec(ordinary, []sdk.Msg{&exec})
	h.tx(t, h.signed(t, &nested, nil, h.ordinary), false)
	sponsoredOrdinary := bank.NewMsgSend(ordinary, recovery, coins)
	h.tx(t, h.signedFee(t, sponsoredOrdinary, nil, wallet, h.ordinary), false)
	require.EqualValues(t, 10_000, h.balance(wallet))
	require.EqualValues(t, 10_000, h.balance(payer))

	h.tx(t, h.signed(t, toRecovery, h.payer, h.wallet, h.payer), true)
	revoke := authz.NewMsgRevoke(wallet, ordinary, sendType)
	h.tx(t, h.signed(t, &revoke, h.payer, h.wallet, h.payer), true)
	ctx = h.app.NewContext(false, tmproto.Header{})
	remaining, _ := h.app.AuthzKeeper.GetAuthorization(ctx, ordinary, wallet, sendType)
	require.Nil(t, remaining)
	require.EqualValues(t, 9995, h.balance(wallet))
	require.EqualValues(t, 9998, h.balance(payer))
	require.EqualValues(t, 10005, h.balance(recovery))
	h.commit(t, 2)
}

func TestRecoveryLockBeginBlockRenewal(t *testing.T) {
	t.Parallel()

	h := newHarness(t, 2)
	due := h.at.Add(time.Second)
	price := base.Price{Denom: denom, BaseValue: sdkmath.LegacyZeroDec(), QuoteValue: sdkmath.NewInt(100)}
	ctx := h.app.NewContext(false, tmproto.Header{})
	h.app.VPNKeeper.Plan.SetPlan(ctx, plan.Plan{
		ID: 1, ProvAddress: sentinel.ProvAddress(address(h.payer)).String(),
		Bytes: sdkmath.NewInt(100), Duration: time.Hour,
		Prices: []base.Price{price}, Status: base.StatusActive, StatusAt: h.at,
	})

	for i, addr := range []sdk.AccAddress{address(h.wallet), address(h.ordinary)} {
		item := subscription.Subscription{
			ID: uint64(i + 1), PlanID: 1, AccAddress: addr.String(), Price: price,
			RenewalPricePolicy: base.RenewalPricePolicyAlways, Status: base.StatusActive,
			InactiveAt: due, StartAt: h.at, StatusAt: h.at,
		}
		h.app.VPNKeeper.Subscription.SetSubscription(ctx, item)
		h.app.VPNKeeper.Subscription.SetSubscriptionForInactiveAt(ctx, item.InactiveAt, item.ID)
		h.app.VPNKeeper.Subscription.SetSubscriptionForRenewalAt(ctx, item.RenewalAt(), item.ID)
	}

	h.commit(t, 1)
	h.begin(2, due)

	ctx = h.app.NewContext(false, tmproto.Header{})
	listed, found := h.app.VPNKeeper.Subscription.GetSubscription(ctx, 1)
	require.True(t, found)
	require.Equal(t, base.StatusInactivePending, listed.Status)
	require.Equal(t, h.at, listed.StartAt)
	unlisted, found := h.app.VPNKeeper.Subscription.GetSubscription(ctx, 2)
	require.True(t, found)
	require.Equal(t, base.StatusActive, unlisted.Status)
	require.Equal(t, due, unlisted.StartAt)
	require.EqualValues(t, 10_000, h.balance(address(h.wallet)))
	require.EqualValues(t, 9900, h.balance(address(h.ordinary)))
	h.commit(t, 2)
}

func TestRecoveryLockSignedWindow(t *testing.T) {
	t.Parallel()

	h := newHarness(t, 3)
	wallet, ordinary, recovery := address(h.wallet), address(h.ordinary), address(h.recovery)
	coins := sdk.NewCoins(sdk.NewInt64Coin(denom, 10))
	fromWallet := bank.NewMsgSend(wallet, ordinary, coins)
	fromOrdinary := bank.NewMsgSend(ordinary, recovery, coins)

	h.commit(t, 1)
	h.begin(2, h.at.Add(time.Second))
	h.tx(t, h.signed(t, fromWallet, nil, h.wallet), true)
	h.commit(t, 2)
	h.begin(3, h.at.Add(2*time.Second))
	h.tx(t, h.signed(t, fromWallet, nil, h.wallet), false)
	h.tx(t, h.signed(t, fromOrdinary, nil, h.ordinary), true)
	h.commit(t, 3)

	h.begin(4, h.at.Add(time.Hour))
	h.commit(t, 4)
	h.begin(5, h.at.Add(time.Hour + time.Second))
	h.tx(t, h.signed(t, fromWallet, nil, h.wallet), true)
	h.commit(t, 5)
}

func TestRecoveryLockSignedUndelegate(t *testing.T) {
	t.Parallel()

	h := newHarness(t, 2)
	wallet, recovery, ordinary := address(h.wallet), address(h.recovery), address(h.ordinary)
	ctx := h.app.NewContext(false, tmproto.Header{})
	h.app.DistributionKeeper.SetDelegatorWithdrawAddr(ctx, wallet, ordinary)
	h.commit(t, 1)
	h.begin(2, h.at.Add(time.Second))

	operator := sdk.ValAddress(ordinary)
	undelegate := staking.NewMsgUndelegate(wallet, operator, sdk.NewInt64Coin(denom, 10))
	h.tx(t, h.signed(t, undelegate, h.payer, h.wallet, h.payer), false)

	set := distr.NewMsgSetWithdrawAddress(wallet, recovery)
	h.tx(t, h.signed(t, set, h.payer, h.wallet, h.payer), true)
	h.commit(t, 2)
	h.begin(3, h.at.Add(2*time.Second))
	h.tx(t, h.signed(t, undelegate, h.payer, h.wallet, h.payer), true)

	ctx = h.app.NewContext(false, tmproto.Header{})
	unbonding, found := h.app.StakingKeeper.GetUnbondingDelegation(ctx, wallet, operator)
	require.True(t, found)
	require.Len(t, unbonding.Entries, 1)
	require.EqualValues(t, 10, unbonding.Entries[0].Balance.Int64())
	require.Equal(t, recovery, h.app.DistributionKeeper.GetDelegatorWithdrawAddr(ctx, wallet))
	h.commit(t, 3)
}
