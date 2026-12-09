package recoverylock

import (
	"errors"
	"fmt"
	"os"

	cmtcfg "github.com/cometbft/cometbft/config"
	cmtjson "github.com/cometbft/cometbft/libs/json"
	"github.com/cometbft/cometbft/node"
	"github.com/cometbft/cometbft/state"
	cmttypes "github.com/cometbft/cometbft/types"
)

// CheckNodeStartup validates the production manifest before the daemon starts.
func CheckNodeStartup(config *cmtcfg.Config, embeddedConsensus bool) error {
	chainID, err := startupChainID(config, embeddedConsensus)
	if err != nil {
		return fmt.Errorf("determine recovery lock chain ID: %w", err)
	}

	if chainID != ChainID {
		return nil
	}

	_, err = Load(true)

	return startupError(chainID, err)
}

func startupError(chainID string, err error) error {
	if chainID == ChainID && err != nil {
		return fmt.Errorf("recovery lock configuration for chain %q: %w", chainID, err)
	}

	return nil
}

func startupChainID(config *cmtcfg.Config, embeddedConsensus bool) (string, error) {
	if embeddedConsensus {
		chainID, err := storedChainID(config)
		if err != nil || chainID != "" {
			return chainID, err
		}
	}

	doc, err := node.DefaultGenesisDocProviderFunc(config)()
	if err != nil {
		// A standalone ABCI app can receive its chain ID from the consensus server.
		if !embeddedConsensus && errors.Is(err, os.ErrNotExist) {
			return "", nil
		}

		return "", fmt.Errorf("read genesis document: %w", err)
	}

	return doc.ChainID, nil
}

func storedChainID(config *cmtcfg.Config) (chainID string, err error) {
	db, err := node.DefaultDBProvider(&node.DBContext{ID: "state", Config: config})
	if err != nil {
		return "", fmt.Errorf("open consensus state: %w", err)
	}

	defer func() {
		if closeErr := db.Close(); closeErr != nil && err == nil {
			err = fmt.Errorf("close consensus state: %w", closeErr)
		}
	}()

	saved, err := state.NewStore(db, state.StoreOptions{}).Load()
	if err != nil {
		return "", fmt.Errorf("load consensus state: %w", err)
	}

	if !saved.IsEmpty() {
		return saved.ChainID, nil
	}

	// CometBFT saves the genesis document before saving the initial consensus state.
	raw, err := db.Get([]byte("genesisDoc"))
	if err != nil {
		return "", fmt.Errorf("load saved genesis: %w", err)
	}

	if len(raw) == 0 {
		return "", nil
	}

	var doc cmttypes.GenesisDoc
	if err := cmtjson.Unmarshal(raw, &doc); err != nil {
		return "", fmt.Errorf("decode saved genesis: %w", err)
	}

	return doc.ChainID, nil
}
