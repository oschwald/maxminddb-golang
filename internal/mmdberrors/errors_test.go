package mmdberrors

import (
	"bytes"
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestNewUnmarshalTypeErrorShortensLongValues(t *testing.T) {
	intType := reflect.TypeFor[int]()
	tests := []struct {
		name  string
		value any
		want  string
	}{
		{
			name:  "string at the limit",
			value: strings.Repeat("a", 1024),
			want:  strings.Repeat("a", 1024) + " (string)",
		},
		{
			name:  "string over the limit",
			value: strings.Repeat("a", 1025),
			want:  strings.Repeat("a", 64) + "...(1025 bytes) (string)",
		},
		{
			name:  "bytes at the limit",
			value: make([]byte, 1024),
			want:  "[" + strings.TrimSuffix(strings.Repeat("0 ", 1024), " ") + "] ([]uint8)",
		},
		{
			name:  "bytes over the limit",
			value: make([]byte, 1025),
			want: "[" + strings.TrimSuffix(strings.Repeat("0 ", 64), " ") +
				"]...(1025 bytes) ([]uint8)",
		},
		{
			name:  "named string over the limit",
			value: namedString(strings.Repeat("a", 1025)),
			want:  strings.Repeat("a", 64) + "...(1025 bytes) (mmdberrors.namedString)",
		},
		{
			// The first 64 bytes differ from the rest.
			name:  "named bytes over the limit",
			value: append(make(namedBytes, 64), bytes.Repeat([]byte{9}, 961)...),
			want: "[" + strings.TrimSuffix(strings.Repeat("0 ", 64), " ") +
				"]...(1025 bytes) (mmdberrors.namedBytes)",
		},
		{
			name:  "string with a String method stays whole",
			value: maskedString(strings.Repeat("a", 1025)),
			want:  "[masked] (mmdberrors.maskedString)",
		},
		{
			name:  "string with an Error method stays whole",
			value: maskedError(strings.Repeat("a", 1025)),
			want:  "[masked] (mmdberrors.maskedError)",
		},
		{
			name:  "string with a Format method stays whole",
			value: maskedFormatter(strings.Repeat("a", 1025)),
			want:  "[masked] (mmdberrors.maskedFormatter)",
		},
		{
			name:  "bytes with a String method stay whole",
			value: make(countedBytes, 1025),
			want:  "1025 (mmdberrors.countedBytes)",
		},
		{
			name:  "slice of a defined uint8 type stays whole",
			value: make([]status, 1025),
			want: "[" + strings.TrimSuffix(strings.Repeat("0 ", 1025), " ") +
				"] ([]mmdberrors.status)",
		},
		{name: "other value", value: uint64(7), want: "7 (uint64)"},
		{name: "nil", value: nil, want: "<nil> (<nil>)"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			require.Equal(t, test.want, NewUnmarshalTypeError(test.value, intType).Value)
		})
	}
}

type (
	namedString     string
	namedBytes      []byte
	maskedString    string
	maskedError     string
	maskedFormatter string
	countedBytes    []byte
	status          uint8
)

func (maskedString) String() string { return "[masked]" }

func (maskedError) Error() string { return "[masked]" }

func (maskedFormatter) Format(state fmt.State, _ rune) {
	if _, err := state.Write([]byte("[masked]")); err != nil {
		panic(err)
	}
}

func (b countedBytes) String() string { return strconv.Itoa(len(b)) }
