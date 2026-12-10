package recoverylock //nolint:testpackage // Tests exercise internal consensus rules.

import (
	"bytes"
	"reflect"
	"slices"
	"testing"

	"github.com/stretchr/testify/require"

	sentinel "github.com/sentinel-official/sentinelhub/v12/types"
)

func TestRecoveryLockManifest(t *testing.T) {
	t.Parallel()

	require.Equal(t, sentinel.Bech32PrefixAccAddr, AccountPrefix)

	typ := reflect.TypeFor[manifest]()

	keys := make([]string, 0, typ.NumField())
	for i := range typ.NumField() {
		keys = append(keys, typ.Field(i).Tag.Get("json"))
	}

	slices.Sort(keys)
	require.Equal(t, manifestFields(), keys)

	config, err := Load(false)
	require.NoError(t, err)
	require.Len(t, config.listed, 546)
	require.EqualValues(t, 0, config.height)
	require.EqualValues(t, 0, config.expiry)

	_, err = Load(true)
	require.ErrorContains(t, err, "activation_height")

	numeric := bytes.ReplaceAll(paramsFile, []byte(`"SET_BEFORE_TAG"`), []byte("2000000000"))
	_, err = load(numeric, listedFile, true)
	require.NoError(t, err)
	_, err = load(bytes.Replace(numeric, []byte("false"), []byte("true"), 1), listedFile, true)
	require.ErrorContains(t, err, "invalid Sentinel release manifest")
	_, err = load(numeric, listedFile[:len(listedFile)-2], true)
	require.ErrorContains(t, err, "checksum")
}
