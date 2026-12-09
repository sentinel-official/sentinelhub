//go:build recoverylock_test

package recoverylock

import sdk "github.com/cosmos/cosmos-sdk/types"

const TestManifestOption = "recoverylock-test-manifest"

func TestManifest(height, expiry int64, listed, recovery, payer sdk.AccAddress) *Config {
	return &Config{
		height:   height,
		expiry:   expiry,
		listed:   map[string]struct{}{string(listed): {}},
		recovery: recovery,
		payers:   map[string]struct{}{string(payer): {}},
	}
}

func testOptions(options AppOptions) *Config {
	config, _ := options.Get(TestManifestOption).(*Config)

	return config
}
