package decoder

import (
	"errors"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

type cursorMapKey string

func (key *cursorMapKey) UnmarshalMaxMindDBCursor(cursor Cursor) (Cursor, error) {
	value, next, err := cursor.ReadString()
	if err == nil {
		*key = cursorMapKey(strings.ToUpper(value))
	}
	return next, err
}

type legacyMapKey string

func (key *legacyMapKey) UnmarshalMaxMindDB(decoder *Decoder) error {
	value, err := decoder.ReadString()
	if err == nil {
		*key = legacyMapKey("legacy:" + value)
	}
	return err
}

type dualMapKey string

func (key *dualMapKey) UnmarshalMaxMindDBCursor(cursor Cursor) (Cursor, error) {
	value, next, err := cursor.ReadString()
	if err == nil {
		*key = dualMapKey("cursor:" + value)
	}
	return next, err
}

func (key *dualMapKey) UnmarshalMaxMindDB(decoder *Decoder) error {
	value, err := decoder.ReadString()
	if err == nil {
		*key = dualMapKey("legacy:" + value)
	}
	return err
}

type skippingMapKey string

func (*skippingMapKey) UnmarshalMaxMindDBCursor(cursor Cursor) (Cursor, error) {
	return cursor.Skip()
}

var errMapKeyCallback = errors.New("map key callback failed")

type errorMapKey string

func (*errorMapKey) UnmarshalMaxMindDBCursor(Cursor) (Cursor, error) {
	return Cursor{}, errMapKeyCallback
}

type retainingMapKey struct {
	value  string
	cursor Cursor
}

func (key *retainingMapKey) UnmarshalMaxMindDBCursor(cursor Cursor) (Cursor, error) {
	value, next, err := cursor.ReadString()
	if err == nil {
		key.value = value
		key.cursor = next
	}
	return next, err
}

func TestMapKeyCustomUnmarshal(t *testing.T) {
	data := []byte{
		0xe1,
		0x42, 'e', 'n',
		0x00, 0x07,
		0x45, 'a', 'f', 't', 'e', 'r',
	}

	t.Run("cursor", func(t *testing.T) {
		result := decodeMapWithTrailingValue[cursorMapKey](t, data)
		require.Equal(t, map[cursorMapKey]bool{"EN": false}, result)
	})

	t.Run("legacy", func(t *testing.T) {
		result := decodeMapWithTrailingValue[legacyMapKey](t, data)
		require.Equal(t, map[legacyMapKey]bool{"legacy:en": false}, result)
	})

	t.Run("cursor takes precedence", func(t *testing.T) {
		result := decodeMapWithTrailingValue[dualMapKey](t, data)
		require.Equal(t, map[dualMapKey]bool{"cursor:en": false}, result)
	})
}

func TestMapKeyCustomUnmarshalValidatesRawKey(t *testing.T) {
	data := []byte{
		0xe1,
		0xa1, 1,
		0x00, 0x07,
	}
	decoder := New(data)
	var result map[skippingMapKey]bool
	require.ErrorContains(t, decoder.Decode(0, &result), "unexpected map key type: Uint16")
}

func TestMapKeyCustomUnmarshalError(t *testing.T) {
	data := []byte{
		0xe1,
		0x42, 'e', 'n',
		0x00, 0x07,
	}
	decoder := New(data)
	var result map[errorMapKey]bool
	err := decoder.Decode(0, &result)
	require.ErrorIs(t, err, errMapKeyCallback)
	require.ErrorContains(t, err, "en")
}

func TestMapKeyCustomUnmarshalRetainedCursor(t *testing.T) {
	data := []byte{
		0xe1,
		0x42, 'e', 'n',
		0x00, 0x07,
	}
	decoder := New(data)
	var result map[retainingMapKey]bool
	require.NoError(t, decoder.Decode(0, &result))
	require.Len(t, result, 1)

	for key, value := range result {
		require.Equal(t, "en", key.value)
		require.False(t, value)
		value, _, err := key.cursor.ReadBool()
		require.NoError(t, err)
		require.False(t, value)
	}
}

var countingStructMapKeyCalls int

type countingStructMapKey struct{ value string }

func (key *countingStructMapKey) UnmarshalMaxMindDBCursor(cursor Cursor) (Cursor, error) {
	countingStructMapKeyCalls++
	value, next, err := cursor.ReadString()
	key.value = value
	return next, err
}

type countingStringMapKey string

func (key *countingStringMapKey) UnmarshalMaxMindDBCursor(cursor Cursor) (Cursor, error) {
	countingStructMapKeyCalls++
	value, next, err := cursor.ReadString()
	*key = countingStringMapKey(value)
	return next, err
}

func TestMapKeyCustomUnmarshalDepthLimit(t *testing.T) {
	t.Run("struct key", func(t *testing.T) {
		testMapKeyCustomUnmarshalDepthLimit(t, reflect.TypeFor[map[countingStructMapKey]bool]())
	})
	t.Run("string key", func(t *testing.T) {
		testMapKeyCustomUnmarshalDepthLimit(t, reflect.TypeFor[map[countingStringMapKey]bool]())
	})
}

func testMapKeyCustomUnmarshalDepthLimit(t *testing.T, mapType reflect.Type) {
	t.Helper()
	for _, mapDepth := range []int{
		maximumDataStructureDepth - 1,
		maximumDataStructureDepth,
		maximumDataStructureDepth + 1,
	} {
		t.Run(strconv.Itoa(mapDepth), func(t *testing.T) {
			typ := mapType
			data := make([]byte, 0, mapDepth*2+5)
			for range mapDepth - 1 {
				typ = reflect.SliceOf(typ)
				data = append(data, 0x01, 0x04)
			}
			data = append(data, 0xe1, 0x41, 'v', 0x00, 0x07)

			countingStructMapKeyCalls = 0
			decoder := New(data)
			err := decoder.Decode(0, reflect.New(typ).Interface())
			if mapDepth > maximumDataStructureDepth {
				require.ErrorContains(t, err, "exceeded maximum data structure depth")
				require.Zero(t, countingStructMapKeyCalls)
				return
			}
			require.NoError(t, err)
			require.Equal(t, 1, countingStructMapKeyCalls)
		})
	}
}

type recursivePointerMapKey *recursivePointerMapKey

func TestEmptyMapWithRecursivePointerKey(t *testing.T) {
	var got map[recursivePointerMapKey]bool
	decoder := New([]byte{0xe0})
	require.NoError(t, decoder.Decode(0, &got))
	require.Empty(t, got)
}

func decodeMapWithTrailingValue[K ~string](t *testing.T, data []byte) map[K]bool {
	t.Helper()
	decoder := New(data)
	result := make(map[K]bool)
	next, err := decoder.decodeValue(0, addressableValue{Value: reflect.ValueOf(&result).Elem()}, 0)
	require.NoError(t, err)
	value, _, err := (Cursor{decoder: &decoder.DataDecoder, offset: next}).ReadString()
	require.NoError(t, err)
	require.Equal(t, "after", value)
	return result
}

// TestStringMapKeyErrorsPastDepthLimit checks that a string-kind key past
// the depth limit still fails with its own error, and that the decoder does
// not call the key unmarshaler.
func TestStringMapKeyErrorsPastDepthLimit(t *testing.T) {
	typ := reflect.TypeFor[map[countingStringMapKey]bool]()
	nesting := make([]byte, 0, maximumDataStructureDepth*2)
	for range maximumDataStructureDepth {
		typ = reflect.SliceOf(typ)
		nesting = append(nesting, 0x01, 0x04)
	}

	tests := []struct {
		name    string
		key     []byte
		wantErr string
	}{
		// The key is a uint16, not a string.
		{name: "malformed key", key: []byte{0xa0}, wantErr: "unexpected map key type: Uint16"},
		{
			name:    "key over the payload allowance",
			key:     stringLeaf(decodePayloadBudgetBytes + 1),
			wantErr: "exceeded maximum decoded record size",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			data := slices.Concat(nesting, []byte{0xe1}, test.key, []byte{0x00, 0x07})
			countingStructMapKeyCalls = 0
			decoder := New(data)
			err := decoder.Decode(0, reflect.New(typ).Interface())
			require.ErrorContains(t, err, test.wantErr)
			require.NotContains(t, err.Error(), "maximum data structure depth")
			require.Zero(t, countingStructMapKeyCalls)
		})
	}
}
