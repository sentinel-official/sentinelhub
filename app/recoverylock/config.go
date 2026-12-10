package recoverylock

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"

	"github.com/cosmos/cosmos-sdk/types/bech32"
)

const (
	ChainID       = "sentinelhub-2"
	AccountPrefix = "sent"
	placeholder   = "SET_BEFORE_TAG"
)

//go:embed params.json
var paramsFile []byte

//go:embed listed.txt
var listedFile []byte

type manifest struct {
	ChainID          string            `json:"chain_id"`
	ActivationHeight json.RawMessage   `json:"activation_height"`
	ExpiryTime       json.RawMessage   `json:"expiry_time"`
	ListCount        int               `json:"list_count"`
	ListSHA256       string            `json:"list_sha256"`
	RecoveryAddress  string            `json:"recovery_address"`
	FeePayers        []string          `json:"fee_payers"`
	TestValues       bool              `json:"test_values"`
	ExitCodes        map[string]string `json:"exit_codes"`
}

func manifestFields() []string {
	return []string{
		"activation_height", "chain_id", "exit_codes", "expiry_time", "fee_payers",
		"list_count", "list_sha256", "recovery_address", "test_values",
	}
}

type Config struct {
	height    int64
	expiry    int64
	recovery  []byte
	payers    map[string]struct{}
	listed    map[string]struct{}
	exitCodes map[string]string
}

func account(address string) ([]byte, error) {
	prefix, data, err := bech32.DecodeAndConvert(address)
	if err != nil {
		return nil, fmt.Errorf("decode account address: %w", err)
	}

	if prefix != AccountPrefix || len(data) != 20 {
		return nil, errors.New("invalid Sentinel account address")
	}

	canonical, err := bech32.ConvertAndEncode(prefix, data)
	if err != nil || canonical != address {
		return nil, errors.New("noncanonical Sentinel account address")
	}

	return data, nil
}

func decodeManifest(data []byte) (manifest, error) {
	var result manifest

	reader := json.NewDecoder(bytes.NewReader(data))

	open, err := reader.Token()
	if err != nil || open != json.Delim('{') {
		return result, errors.New("expected manifest object")
	}

	fields := manifestFields()

	seen := make(map[string]bool, len(fields))
	for _, field := range fields {
		seen[field] = false
	}

	for reader.More() {
		token, err := reader.Token()
		if err != nil {
			return result, fmt.Errorf("read manifest field: %w", err)
		}

		field, valid := token.(string)

		duplicate, known := seen[field]
		if !valid || !known || duplicate {
			return result, fmt.Errorf("invalid or duplicate manifest field %q", field)
		}

		var value json.RawMessage
		if err := reader.Decode(&value); err != nil {
			return result, fmt.Errorf("decode manifest field %q: %w", field, err)
		}

		if bytes.Equal(value, []byte("null")) {
			return result, fmt.Errorf("null manifest field %q", field)
		}

		seen[field] = true
	}

	for _, field := range fields {
		if !seen[field] {
			return result, fmt.Errorf("missing manifest field %q", field)
		}
	}

	if err := json.Unmarshal(data, &result); err != nil {
		return result, fmt.Errorf("decode manifest: %w", err)
	}

	return result, nil
}

// Load validates the embedded manifest. A release requires both window values.
func Load(release bool) (*Config, error) {
	return load(paramsFile, listedFile, release)
}

type AppOptions interface {
	Get(key string) any
}

// LoadForApp returns the policy and a guard for the authoritative ABCI chain ID.
func LoadForApp(options AppOptions) (*Config, func(string)) {
	if test := testOptions(options); test != nil {
		return test, func(string) {}
	}

	return appManifest(paramsFile, listedFile)
}

func appManifest(data, list []byte) (*Config, func(string)) {
	config, err := load(data, list, true)
	if err != nil {
		config = &Config{}
	}

	return config, func(chainID string) {
		if err := startupError(chainID, err); err != nil {
			panic(err)
		}
	}
}

func load(data, list []byte, release bool) (*Config, error) {
	p, err := decodeManifest(data)
	if err != nil {
		return nil, err
	}

	if p.ChainID != ChainID || p.TestValues {
		return nil, errors.New("invalid Sentinel release manifest")
	}

	for _, checksum := range slices.Sorted(maps.Keys(p.ExitCodes)) {
		raw, err := hex.DecodeString(checksum)

		kind := p.ExitCodes[checksum]
		if err != nil || len(raw) != sha256.Size || checksum != hex.EncodeToString(raw) ||
			exitSchema(kind) == nil {
			return nil, errors.New("invalid contract exit checksum or kind")
		}
	}

	sum := sha256.Sum256(list)
	if p.ListCount < 1 || p.ListSHA256 != hex.EncodeToString(sum[:]) {
		return nil, errors.New("invalid wallet list checksum or count")
	}

	c := &Config{
		payers:    make(map[string]struct{}, len(p.FeePayers)),
		exitCodes: p.ExitCodes,
		listed:    make(map[string]struct{}, p.ListCount),
	}

	c.recovery, err = account(p.RecoveryAddress)
	if err != nil {
		return nil, err
	}

	for _, address := range p.FeePayers {
		payer, err := account(address)
		if err != nil {
			return nil, err
		}

		c.payers[string(payer)] = struct{}{}
	}

	if len(c.payers) != len(p.FeePayers) || len(c.payers) < 2 || c.payer(c.recovery) {
		return nil, errors.New("invalid fee payer set")
	}

	lines := bufio.NewScanner(bytes.NewReader(list))
	for lines.Scan() {
		address, err := account(lines.Text())
		if err != nil {
			return nil, err
		}

		if c.contains(address) || c.payer(address) || bytes.Equal(c.recovery, address) {
			return nil, errors.New("invalid listed address")
		}

		c.listed[string(address)] = struct{}{}
	}

	if err := lines.Err(); err != nil {
		return nil, fmt.Errorf("read wallet list: %w", err)
	}

	if len(c.listed) != p.ListCount {
		return nil, errors.New("wallet list count mismatch")
	}

	c.height, err = windowValue(p.ActivationHeight, release)
	if err != nil {
		return nil, fmt.Errorf("activation_height: %w", err)
	}

	c.expiry, err = windowValue(p.ExpiryTime, release)
	if err != nil {
		return nil, fmt.Errorf("expiry_time: %w", err)
	}

	return c, nil
}

func windowValue(value json.RawMessage, release bool) (int64, error) {
	if string(value) == strconv.Quote(placeholder) && !release {
		return 0, nil
	}

	n, err := strconv.ParseInt(string(value), 10, 64)
	if err != nil || n <= 0 {
		return 0, errors.New("a positive window value is required")
	}

	return n, nil
}

func (c *Config) contains(address []byte) bool {
	_, ok := c.listed[string(address)]

	return ok
}

func (c *Config) payer(address []byte) bool {
	_, ok := c.payers[string(address)]

	return ok
}
