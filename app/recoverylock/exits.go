package recoverylock

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"slices"
)

type exitField uint8

const (
	exitValue exitField = iota
	exitAbsent
	exitRecipient
	exitRecovery
)

func exitSchema(kind string) map[string]map[string]exitField {
	switch kind {
	case "cw20":
		return map[string]map[string]exitField{"transfer": {"amount": exitValue, "recipient": exitRecovery}}
	case "cw721":
		return map[string]map[string]exitField{"transfer_nft": {"token_id": exitValue, "recipient": exitRecovery}}
	case "cw20-stake", "dao-voting-token-staked":
		return map[string]map[string]exitField{"unstake": {"amount": exitValue}, "claim": {}}
	case "cw20-stake-external-rewards":
		return map[string]map[string]exitField{"claim": {}}
	case "dao-voting-cw721-staked":
		return map[string]map[string]exitField{"unstake": {"token_ids": exitValue}, "claim_nfts": {}}
	case "wyndex-stake", "wynd-stake":
		return map[string]map[string]exitField{
			"unbond":           {"tokens": exitValue, "unbonding_period": exitValue},
			"claim":            {},
			"withdraw_rewards": {"owner": exitAbsent, "receiver": exitRecipient},
		}
	default:
		return nil
	}
}

func (l *Lock) checkExitData(schema map[string]map[string]exitField, payload []byte, sender string) bool {
	top, err := singleJSON(payload)
	if err != nil || len(top) != 1 {
		return false
	}

	action := slices.Sorted(maps.Keys(top))[0]

	fields, ok := schema[action]
	if !ok {
		return false
	}

	body, err := singleJSON(top[action])
	if err != nil {
		return false
	}

	for _, field := range slices.Sorted(maps.Keys(body)) {
		rule, ok := fields[field]
		if !ok || !l.exitFieldAllowed(rule, body[field], sender) {
			return false
		}
	}

	if fields["recipient"] == exitRecovery {
		return l.exitFieldAllowed(exitRecovery, body["recipient"], sender)
	}

	return true
}

func (l *Lock) exitFieldAllowed(rule exitField, raw json.RawMessage, sender string) bool {
	switch rule {
	case exitValue:
		return true
	case exitAbsent:
		return bytes.Equal(raw, []byte("null"))
	case exitRecipient:
		if bytes.Equal(raw, []byte("null")) {
			return true
		}

		var address string

		return json.Unmarshal(raw, &address) == nil && (address == sender || l.recoveryAddress(address))
	case exitRecovery:
		var address string

		return json.Unmarshal(raw, &address) == nil && l.recoveryAddress(address)
	default:
		return false
	}
}

var errJSON = errors.New("invalid or duplicate JSON field")

func singleJSON(data []byte) (map[string]json.RawMessage, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()

	object, err := jsonObject(dec)
	if err != nil {
		return nil, err
	}

	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, errJSON
	}

	return object, nil
}

func jsonObject(dec *json.Decoder) (map[string]json.RawMessage, error) {
	open, err := dec.Token()
	if err != nil || open != json.Delim('{') {
		return nil, errJSON
	}

	object := make(map[string]json.RawMessage)

	for dec.More() {
		token, err := dec.Token()
		if err != nil {
			return nil, errJSON
		}

		field, ok := token.(string)
		if _, exists := object[field]; !ok || exists {
			return nil, errJSON
		}

		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return nil, errJSON
		}

		object[field] = raw
	}

	if closeToken, err := dec.Token(); err != nil || closeToken != json.Delim('}') {
		return nil, errJSON
	}

	return object, nil
}
