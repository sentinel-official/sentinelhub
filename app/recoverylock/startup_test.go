package recoverylock //nolint:testpackage // Tests exercise internal manifest loading.

import (
	"bytes"
	"path/filepath"
	"testing"
	"time"

	cmtcfg "github.com/cometbft/cometbft/config"
	"github.com/cometbft/cometbft/crypto/ed25519"
	"github.com/cometbft/cometbft/node"
	"github.com/cometbft/cometbft/state"
	cmttypes "github.com/cometbft/cometbft/types"
	"github.com/stretchr/testify/require"
)

const otherChain = "sentinel-test"

func TestRecoveryLockStartupManifest(t *testing.T) {
	t.Parallel()

	valid := bytes.ReplaceAll(paramsFile, []byte(`"SET_BEFORE_TAG"`), []byte("2000000000"))

	cases := []struct {
		name string
		from string
		to   string
		want string
	}{
		{"pending activation", `"activation_height": 2000000000`, `"activation_height": "SET_BEFORE_TAG"`, "activation_height: a positive window value is required"},
		{"pending expiry", `"expiry_time": 2000000000`, `"expiry_time": "SET_BEFORE_TAG"`, "expiry_time: a positive window value is required"},
		{"test values", `"test_values": false`, `"test_values": true`, "invalid Sentinel release manifest"},
		{"wrong checksum", `"list_sha256": "`, `"list_sha256": "0`, "invalid wallet list checksum or count"},
		{"wrong count", `"list_count": 546`, `"list_count": 547`, "wallet list count mismatch"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			data := bytes.Replace(valid, []byte(tc.from), []byte(tc.to), 1)
			require.False(t, bytes.Equal(valid, data))

			_, requireManifest := appManifest(data, listedFile)

			require.NotPanics(t, func() { requireManifest(otherChain) })
			require.PanicsWithError(t, `recovery lock configuration for chain "sentinelhub-2": `+tc.want, func() { requireManifest(ChainID) })
		})
	}

	config, requireManifest := appManifest(valid, listedFile)
	require.Positive(t, config.height)
	require.Positive(t, config.expiry)
	require.NotPanics(t, func() { requireManifest(ChainID) })
}

func TestRecoveryLockDaemonStartup(t *testing.T) {
	t.Parallel()

	config := cmtcfg.DefaultConfig().SetRoot(t.TempDir())
	config.Genesis = filepath.Join(config.RootDir, "genesis.json")

	production := &cmttypes.GenesisDoc{
		ChainID:     ChainID,
		GenesisTime: time.Unix(1, 0).UTC(),
		Validators:  []cmttypes.GenesisValidator{{PubKey: ed25519.PubKey(bytes.Repeat([]byte{1}, ed25519.PubKeySize)), Power: 1}},
	}
	testGenesis := &cmttypes.GenesisDoc{ChainID: otherChain, GenesisTime: production.GenesisTime}

	require.NoError(t, production.SaveAs(config.GenesisFile()))
	require.ErrorContains(t, CheckNodeStartup(config, true), "activation_height")
	require.ErrorContains(t, CheckNodeStartup(config, false), "activation_height")
	require.NoError(t, testGenesis.SaveAs(config.GenesisFile()))
	require.NoError(t, CheckNodeStartup(config, true))

	db, err := node.DefaultDBProvider(&node.DBContext{ID: "state", Config: config})
	require.NoError(t, err)

	_, _, err = node.LoadStateFromDBOrGenesisDocProvider(db, func() (*cmttypes.GenesisDoc, error) {
		return production, nil
	})
	require.NoError(t, err)
	require.NoError(t, db.Close())

	require.ErrorContains(t, CheckNodeStartup(config, true), "activation_height")

	db, err = node.DefaultDBProvider(&node.DBContext{ID: "state", Config: config})
	require.NoError(t, err)

	saved, err := state.MakeGenesisState(production)
	require.NoError(t, err)
	require.NoError(t, state.NewStore(db, state.StoreOptions{}).Save(saved))
	require.NoError(t, db.Close())

	require.ErrorContains(t, CheckNodeStartup(config, true), "activation_height")
}
