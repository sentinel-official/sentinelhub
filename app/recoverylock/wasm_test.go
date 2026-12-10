package recoverylock //nolint:testpackage // Tests exercise internal consensus rules.

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"testing"

	wasm "github.com/CosmWasm/wasmd/x/wasm/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/types/bech32"
	"github.com/stretchr/testify/require"
)

type fakeWasm struct {
	checksum []byte
	owner    string
}

func (w *fakeWasm) GetContractInfo(sdk.Context, sdk.AccAddress) *wasm.ContractInfo {
	return &wasm.ContractInfo{CodeID: 1}
}

func (w *fakeWasm) GetCodeInfo(sdk.Context, uint64) *wasm.CodeInfo {
	return &wasm.CodeInfo{CodeHash: w.checksum}
}

func (w *fakeWasm) QuerySmart(sdk.Context, sdk.AccAddress, []byte) ([]byte, error) {
	data, err := json.Marshal(map[string]string{"owner": w.owner})
	if err != nil {
		return nil, fmt.Errorf("encode owner: %w", err)
	}

	return data, nil
}

func testAddress(t *testing.T, value byte) (string, []byte) {
	t.Helper()

	payload := bytes.Repeat([]byte{value}, 20)
	address, err := bech32.ConvertAndEncode(AccountPrefix, payload)
	require.NoError(t, err)

	return address, payload
}

func TestRecoveryLockWasmSpends(t *testing.T) {
	t.Parallel()

	wallet, walletID := testAddress(t, 1)
	recovery, recoveryID := testAddress(t, 2)
	ordinary, _ := testAddress(t, 3)
	contract, _ := testAddress(t, 4)
	ctx := sdk.Context{}.WithGasMeter(sdk.NewInfiniteGasMeter())
	lock := New(&Config{listed: map[string]struct{}{string(walletID): {}}, recovery: recoveryID}, nil)
	reader := &fakeWasm{owner: ordinary, checksum: bytes.Repeat([]byte{1}, 32)}
	lock.SetWasm(reader)

	for _, action := range []string{"transfer_from", "send_from", "burn_from"} {
		body, err := json.Marshal(map[string]map[string]string{action: {"owner": wallet}})
		require.NoError(t, err)

		msg := &wasm.MsgExecuteContract{Sender: ordinary, Contract: contract, Msg: body}
		require.ErrorIs(t, lock.checkContractSpend(ctx, msg, false), errLocked)
	}

	nft := &wasm.MsgExecuteContract{
		Sender: ordinary, Contract: contract,
		Msg: []byte(`{"transfer_nft":{"token_id":"1","recipient":"` + ordinary + `"}}`),
	}
	require.NoError(t, lock.checkContractSpend(ctx, nft, true))

	reader.owner = wallet

	require.ErrorIs(t, lock.checkContractSpend(ctx, nft, true), errLocked)

	nft.Sender = wallet
	nft.Msg = []byte(`{"transfer_nft":{"token_id":"1","recipient":"` + recovery + `"}}`)
	require.False(t, lock.contractExit(ctx, nft))

	checksum := hex.EncodeToString(reader.checksum)
	lock.config.exitCodes = map[string]string{checksum: "cw721"}
	require.True(t, lock.contractExit(ctx, nft))

	reader.checksum = bytes.Repeat([]byte{2}, 32)

	require.False(t, lock.contractExit(ctx, nft))
}

func TestRecoveryLockPositionExitSchema(t *testing.T) {
	t.Parallel()

	sender, _ := testAddress(t, 1)
	recovery, recipient := testAddress(t, 2)
	other, _ := testAddress(t, 3)
	l := New(&Config{recovery: recipient}, nil)
	schema := exitSchema("wyndex-stake")

	require.True(t, l.checkExitData(schema, []byte(`{"claim":{}}`), sender))
	require.True(t, l.checkExitData(schema, []byte(`{"withdraw_rewards":{"receiver":"`+recovery+`"}}`), sender))
	require.False(t, l.checkExitData(schema, []byte(`{"withdraw_rewards":{"receiver":"`+other+`"}}`), sender))
	require.False(t, l.checkExitData(schema, []byte(`{"withdraw_rewards":{"owner":"`+other+`"}}`), sender))
	require.False(t, l.checkExitData(schema, []byte(`{"claim":{},"claim":{}}`), sender))
	require.False(t, l.checkExitData(schema, []byte(`{"withdraw_rewards":{"receiver":null,"receiver":null}}`), sender))
}
