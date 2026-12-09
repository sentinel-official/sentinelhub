package recoverylock

import (
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/types/module"
	upgrade "github.com/cosmos/cosmos-sdk/x/upgrade/types"
)

const UpgradeName = "recovery_lock"

// UpgradeHandler preserves module versions because the lock adds no stores.
func UpgradeHandler(_ sdk.Context, _ upgrade.Plan, versions module.VersionMap) (module.VersionMap, error) {
	if _, err := Load(true); err != nil {
		return nil, err
	}

	return versions, nil
}
