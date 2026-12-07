package mmdbdata

import (
	"bytes"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/oschwald/maxminddb-golang/v2/internal/mmdberrors"
)

func TestNormalizeUnmarshalErrorPreservesDirectOffset(t *testing.T) {
	decoder := NewDecoder([]byte{0x41, 'x'}, 0)
	_, _, err := decoder.Cursor().ReadBool()
	require.Error(t, err)

	normalized := NormalizeUnmarshalError[bool](err)
	var contextError mmdberrors.ContextualError
	require.ErrorAs(t, normalized, &contextError)
	require.Zero(t, contextError.Offset)
	var typeError mmdberrors.UnmarshalTypeError
	require.ErrorAs(t, normalized, &typeError)
	require.Equal(t, reflect.TypeFor[bool](), typeError.Type)
}

func TestNormalizeUnmarshalErrorLeavesNestedMismatchAlone(t *testing.T) {
	decoder := NewDecoder([]byte{0x41, 'x'}, 0)
	_, _, err := decoder.Cursor().ReadBool()
	require.Error(t, err)
	custom := fmt.Errorf("custom unmarshaler: %w", err)

	normalized := NormalizeUnmarshalError[string](custom)
	require.Equal(t, custom, normalized)
	var mismatch UnexpectedKindError
	require.ErrorAs(t, normalized, &mismatch)
	var typeError mmdberrors.UnmarshalTypeError
	require.NotErrorAs(t, normalized, &typeError)
}

func TestNormalizeUnmarshalErrorReportsKindName(t *testing.T) {
	decoder := NewDecoder([]byte{0x41, 's'}, 0)
	_, err := decoder.ReadUint16()
	require.Error(t, err)

	require.EqualError(
		t,
		NormalizeUnmarshalError[uint16](err),
		"at offset 0: maxminddb: cannot unmarshal String into type uint16",
	)

	var contextError mmdberrors.ContextualError
	require.ErrorAs(t, err, &contextError)
	require.EqualError(
		t,
		NormalizeUnmarshalError[uint16](contextError.Err),
		"maxminddb: cannot unmarshal String into type uint16",
	)
}

func TestNewUnmarshalTypeError(t *testing.T) {
	err := NewUnmarshalTypeError[uint8](uint64(256))
	var typeError mmdberrors.UnmarshalTypeError
	require.ErrorAs(t, err, &typeError)
	require.Equal(t, reflect.TypeFor[uint8](), typeError.Type)
}

func TestNewUnmarshalTypeErrorShortensNamedBytes(t *testing.T) {
	type rawValue []byte
	// The first 64 bytes differ from the rest.
	value := append(make(rawValue, 64), bytes.Repeat([]byte{9}, 961)...)
	err := NewUnmarshalTypeError[int](value)
	want := "maxminddb: cannot unmarshal [" +
		strings.TrimSuffix(strings.Repeat("0 ", 64), " ") +
		"]...(1025 bytes) (mmdbdata.rawValue) into type int"
	require.EqualError(t, err, want)
}

type maskedString string

func (maskedString) String() string { return "[masked]" }

func TestNewUnmarshalTypeErrorKeepsCustomString(t *testing.T) {
	err := NewUnmarshalTypeError[int](maskedString(strings.Repeat("a", 1025)))
	require.EqualError(
		t, err, "maxminddb: cannot unmarshal [masked] (mmdbdata.maskedString) into type int",
	)
}

func TestNewInvalidDatabaseError(t *testing.T) {
	err := NewInvalidDatabaseError("duplicate map key %q", "city")
	var invalidDatabase InvalidDatabaseError
	require.ErrorAs(t, err, &invalidDatabase)
	require.EqualError(t, err, `duplicate map key "city"`)
}

func TestKindSet(t *testing.T) {
	set := NewKindSet(KindFloat32, KindFloat64)
	require.True(t, set.Contains(KindFloat32))
	require.True(t, set.Contains(KindFloat64))
	require.False(t, set.Contains(KindString))
	require.Equal(t, "Float64 or Float32", set.String())
}
