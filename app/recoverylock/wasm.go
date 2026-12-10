package recoverylock

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"

	wasm "github.com/CosmWasm/wasmd/x/wasm/types"
	store "github.com/cosmos/cosmos-sdk/store/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/types/bech32"
)

type WasmReader interface {
	GetContractInfo(ctx sdk.Context, contract sdk.AccAddress) *wasm.ContractInfo
	GetCodeInfo(ctx sdk.Context, codeID uint64) *wasm.CodeInfo
	QuerySmart(ctx sdk.Context, contract sdk.AccAddress, query []byte) ([]byte, error)
}

func (l *Lock) contractExit(ctx sdk.Context, m *wasm.MsgExecuteContract) bool {
	if l.wasm == nil || !m.Funds.Empty() || len(l.config.exitCodes) == 0 {
		return false
	}

	addr, err := contractAddress(m.Contract)
	if err != nil {
		return false
	}

	contract := l.wasm.GetContractInfo(ctx, addr)
	if contract == nil {
		return false
	}

	code := l.wasm.GetCodeInfo(ctx, contract.CodeID)
	if code == nil {
		return false
	}

	kind := l.config.exitCodes[hex.EncodeToString(code.CodeHash)]

	return l.checkExitData(exitSchema(kind), m.Msg, m.Sender)
}

func contractAddress(address string) (sdk.AccAddress, error) {
	prefix, data, err := bech32.DecodeAndConvert(address)
	if err != nil {
		return nil, fmt.Errorf("decode contract address: %w", err)
	}

	if prefix != AccountPrefix || (len(data) != 20 && len(data) != 32) {
		return nil, errors.New("invalid contract address")
	}

	return data, nil
}

func (l *Lock) checkContractSpend(ctx sdk.Context, msg sdk.Msg, stateful bool) error {
	m, ok := msg.(*wasm.MsgExecuteContract)
	if !ok {
		return nil
	}

	var top map[string]json.RawMessage
	if json.Unmarshal(m.Msg, &top) == nil && l.listedDelegatedSpend(top) {
		return errLocked
	}

	if !stateful || l.wasm == nil {
		return nil
	}

	for _, action := range []string{"transfer_nft", "send_nft", "burn", "approve", "revoke"} {
		var body map[string]json.RawMessage

		var token string

		if json.Unmarshal(top[action], &body) != nil || json.Unmarshal(body["token_id"], &token) != nil {
			continue
		}

		addr, err := contractAddress(m.Contract)
		if err != nil {
			continue
		}

		if owner := l.ownerOf(ctx, addr, token); l.config.contains(owner) {
			sender, err := account(m.Sender)
			if err == nil && l.config.contains(sender) && l.contractExit(ctx, m) {
				continue
			}

			return errLocked
		}
	}

	return nil
}

func (l *Lock) listedDelegatedSpend(top map[string]json.RawMessage) bool {
	for _, action := range []string{"transfer_from", "send_from", "burn_from", "withdraw_rewards"} {
		var body map[string]json.RawMessage
		if json.Unmarshal(top[action], &body) != nil {
			continue
		}

		var owner string
		if json.Unmarshal(body["owner"], &owner) == nil && l.listedAccount(owner) {
			return true
		}
	}

	return false
}

func (l *Lock) ownerOf(ctx sdk.Context, contract sdk.AccAddress, token string) []byte {
	query, err := json.Marshal(map[string]map[string]string{"owner_of": {"token_id": token}})
	if err != nil {
		return nil
	}

	meter := store.NewGasMeter(1_000_000)
	data, err := l.queryOwner(ctx.WithGasMeter(meter), contract, query)
	ctx.GasMeter().ConsumeGas(meter.GasConsumedToLimit(), "recovery lock owner query")

	if err != nil {
		return nil
	}

	var result struct {
		Owner string `json:"owner"`
	}
	if json.Unmarshal(data, &result) != nil {
		return nil
	}

	owner, err := account(result.Owner)
	if err != nil {
		return nil
	}

	return owner
}

func (l *Lock) queryOwner(ctx sdk.Context, addr sdk.AccAddress, query []byte) (data []byte, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			if _, ok := recovered.(store.ErrorOutOfGas); !ok {
				panic(recovered)
			}

			err = errLocked
		}
	}()

	data, err = l.wasm.QuerySmart(ctx, addr, query)
	if err != nil {
		return nil, fmt.Errorf("query NFT owner: %w", err)
	}

	return data, nil
}
