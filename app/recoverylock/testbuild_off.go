//go:build !recoverylock_test

package recoverylock

func testOptions(AppOptions) *Config {
	return nil
}
