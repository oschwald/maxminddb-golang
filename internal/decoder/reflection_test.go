package decoder

import (
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"unsafe"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBool(t *testing.T) {
	bools := map[string]any{
		"0007": false,
		"0107": true,
	}

	validateDecoding(t, bools)
}

func TestDouble(t *testing.T) {
	doubles := map[string]any{
		"680000000000000000": 0.0,
		"683FE0000000000000": 0.5,
		"68400921FB54442EEA": 3.14159265359,
		"68405EC00000000000": 123.0,
		"6841D000000007F8F4": 1073741824.12457,
		"68BFE0000000000000": -0.5,
		"68C00921FB54442EEA": -3.14159265359,
		"68C1D000000007F8F4": -1073741824.12457,
	}
	validateDecoding(t, doubles)
}

func TestFloat(t *testing.T) {
	floats := map[string]any{
		"040800000000": float32(0.0),
		"04083F800000": float32(1.0),
		"04083F8CCCCD": float32(1.1),
		"04084048F5C3": float32(3.14),
		"0408461C3FF6": float32(9999.99),
		"0408BF800000": float32(-1.0),
		"0408BF8CCCCD": float32(-1.1),
		"0408C048F5C3": -float32(3.14),
		"0408C61C3FF6": float32(-9999.99),
	}
	validateDecoding(t, floats)
}

func TestInt32(t *testing.T) {
	int32s := map[string]any{
		"0001":         int32(0),
		"0401ffffffff": int32(-1),
		"0101ff":       int32(255),
		"0401ffffff01": int32(-255),
		"020101f4":     int32(500),
		"0401fffffe0c": int32(-500),
		"0201ffff":     int32(65535),
		"0401ffff0001": int32(-65535),
		"0301ffffff":   int32(16777215),
		"0401ff000001": int32(-16777215),
		"04017fffffff": int32(2147483647),
		"040180000001": int32(-2147483647),
	}
	validateDecoding(t, int32s)
}

func TestNegativeInt32DoesNotDecodeIntoUint(t *testing.T) {
	inputBytes, err := hex.DecodeString("0401ffffffff")
	require.NoError(t, err)

	d := New(inputBytes)

	var result uint64
	err = d.Decode(0, &result)
	require.Error(t, err)
	assert.Equal(t, uint64(0), result)
	assert.Contains(t, err.Error(), "cannot unmarshal -1 (int32) into type uint64")
}

// TestReflectUintOverflowFallback exercises the platform-width guard in
// tryFastDecodeTyped's reflect.Uint case: when the DB encodes a uint64
// value that does not fit in the platform's uint, the fast path must
// return false so the slow path can decide (succeed on 64-bit; report an
// overflow error on 32-bit). The fast path silently truncating would
// regress callers that rely on the slow path's overflow check.
func TestReflectUintOverflowFallback(t *testing.T) {
	type record struct {
		N uint `maxminddb:"n"`
	}

	// Map {n: 0x1_0000_0000} — 33-bit value, fits in uint64 but overflows uint32.
	data := []byte{
		0xe1,      // map size 1
		0x41, 'n', // key "n"
		0x05, 0x02, // ctrl: extended, size=5; kind = uint64
		0x01, 0x00, 0x00, 0x00, 0x00, // big-endian 0x100000000
	}

	d := New(data)
	var result record
	err := d.Decode(0, &result)

	const want uint64 = 1 << 32
	if unsafe.Sizeof(uint(0)) >= 8 {
		require.NoError(t, err)
		require.Equal(t, want, uint64(result.N))
	} else {
		require.Error(t, err, "32-bit platforms must surface the overflow")
		require.ErrorContains(t, err, "cannot unmarshal")
	}
}

// TestReflectUintFromMultipleSourceKinds covers the three KindUint*
// cases that tryFastDecodeTyped's reflect.Uint branch accepts for a
// plain `uint` field. KindUint64 is already exercised by the overflow
// test above; this fills in KindUint16 and KindUint32 so a copy-paste
// error (wrong decoder, shift, or SetUint conversion) in either branch
// would surface.
func TestReflectUintFromMultipleSourceKinds(t *testing.T) {
	type record struct {
		N uint `maxminddb:"n"`
	}

	cases := []struct {
		name string
		data []byte
		want uint
	}{
		{
			name: "KindUint16",
			data: []byte{0xe1, 0x41, 'n', 0xa1, 0x2a}, // map{n: uint16(42)}
			want: 42,
		},
		{
			name: "KindUint32",
			data: []byte{0xe1, 0x41, 'n', 0xc1, 0x2a}, // map{n: uint32(42)}
			want: 42,
		},
		{
			name: "KindUint64",
			data: []byte{0xe1, 0x41, 'n', 0x01, 0x02, 0x2a}, // map{n: uint64(42)}
			want: 42,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := New(tc.data)
			var result record
			require.NoError(t, d.Decode(0, &result))
			require.Equal(t, tc.want, result.N)
		})
	}
}

var errCustomRootUnmarshaler = errors.New("custom root unmarshaler rejected record")

type (
	namedRootLegacyRecord  struct{}
	namedRootLegacyPointer *namedRootLegacyRecord
	namedRootCursorRecord  struct{}
	namedRootCursorPointer *namedRootCursorRecord
)

func (*namedRootLegacyRecord) UnmarshalMaxMindDB(*Decoder) error {
	return errCustomRootUnmarshaler
}

func (*namedRootCursorRecord) UnmarshalMaxMindDBCursor(Cursor) (Cursor, error) {
	return Cursor{}, errCustomRootUnmarshaler
}

func TestNamedRootPointerCustomUnmarshaler(t *testing.T) {
	cases := []struct {
		name string
		data []byte
	}{
		{name: "map", data: []byte{0xe0}},
		{name: "pointer_map", data: []byte{0x20, 0x02, 0xe0}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := New(tc.data)

			var legacy namedRootLegacyRecord
			require.ErrorIs(
				t,
				d.Decode(0, namedRootLegacyPointer(&legacy)),
				errCustomRootUnmarshaler,
			)

			var cursor namedRootCursorRecord
			require.ErrorIs(
				t,
				d.Decode(0, namedRootCursorPointer(&cursor)),
				errCustomRootUnmarshaler,
			)
		})
	}
}

func TestDecodeRootStructPreservesActiveBudget(t *testing.T) {
	type record struct {
		Name string `maxminddb:"name"`
	}

	data := []byte{0xe1, 0x44, 'n', 'a', 'm', 'e', 0x43, 'f', 'o', 'o'}
	base := NewWithoutStringCache(data)
	bounded := newBudgetedDecoder(&base)
	initialBudget := bounded.budgetRemaining
	initialPayload := bounded.payloadRemaining

	var got record
	require.NoError(t, bounded.Decode(0, &got))
	require.Equal(t, "foo", got.Name)
	require.Equal(t, initialBudget-2, bounded.budgetRemaining)
	require.Equal(t, initialPayload-3, bounded.payloadRemaining)
}

func TestFastDecodePointerFieldDoesNotAllocateOnTypeError(t *testing.T) {
	inputBytes, err := hex.DecodeString("e14173c101")
	require.NoError(t, err)

	d := New(inputBytes)

	var result struct {
		S *string `maxminddb:"s"`
	}
	err = d.Decode(0, &result)
	require.Error(t, err)
	assert.Nil(t, result.S)
	assert.Contains(t, err.Error(), "cannot unmarshal 1 (uint64) into type string")
}

func TestPreparedSliceCapacityMatchesLength(t *testing.T) {
	type record struct {
		Nums []uint32 `maxminddb:"nums"`
	}
	// Map {"nums": [uint32(10), uint32(20), uint32(30)]}
	data := []byte{
		0xe1,
		0x44, 'n', 'u', 'm', 's',
		0x03, 0x04,
		0xc1, 10,
		0xc1, 20,
		0xc1, 30,
	}
	d := New(data)

	// Fresh nil slice in struct field (dispatchSlice)
	var rec record
	require.NoError(t, d.Decode(0, &rec))
	require.Equal(t, []uint32{10, 20, 30}, rec.Nums)
	require.Equal(t, len(rec.Nums), cap(rec.Nums))

	// Under-capacity slice grows to exact len == cap
	rec.Nums = make([]uint32, 1)
	rec.Nums[0] = 99
	require.NoError(t, d.Decode(0, &rec))
	require.Equal(t, []uint32{10, 20, 30}, rec.Nums)
	require.Equal(t, len(rec.Nums), cap(rec.Nums))

	// Over-capacity slice preserves existing capacity and zeroes tail
	backing := make([]uint32, 5, 8)
	for i := range backing {
		backing[i] = 77
	}
	rec.Nums = backing
	require.NoError(t, d.Decode(0, &rec))
	require.Equal(t, []uint32{10, 20, 30}, rec.Nums)
	require.Equal(t, 8, cap(rec.Nums))
	require.Equal(t, []uint32{10, 20, 30, 0, 0}, rec.Nums[:5])

	// Top-level slice decode (decodeSlice)
	var topSlice []uint32
	require.NoError(t, d.Decode(6, &topSlice))
	require.Equal(t, []uint32{10, 20, 30}, topSlice)
	require.Equal(t, len(topSlice), cap(topSlice))
}

func TestTryDecodeSliceWithInfoActivatesBudget(t *testing.T) {
	type record struct {
		Items []string `maxminddb:"items"`
	}
	fields := cachedFieldsForType(reflect.TypeFor[record]())
	info := fields.namedFields["items"]
	require.NotNil(t, info)

	// Valid slice [ "ok" ] decoded with unbudgeted decoder (budgetRemaining == 0)
	d := New([]byte{0x01, 0x04, 0x42, 'o', 'k'})
	var items []string
	nextOffset, ok, err := d.tryDecodeSliceWithInfo(
		0,
		addressableValue{Value: reflect.ValueOf(&items).Elem()},
		0,
		info,
	)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, uint(5), nextOffset)
	require.Equal(t, []string{"ok"}, items)
}

func TestStructSliceMaxDepthBoundary(t *testing.T) {
	for _, pointer := range []bool{false, true} {
		name := "struct"
		elem := reflect.TypeFor[struct{}]()
		if pointer {
			name = "pointer_struct"
			elem = reflect.PointerTo(elem)
		}
		t.Run(name, func(t *testing.T) {
			typ := reflect.StructOf([]reflect.StructField{
				{
					Name: "Items",
					Type: reflect.SliceOf(elem),
					Tag:  `maxminddb:"items"`,
				},
			})
			data := make([]byte, 0, 1030)
			for range 510 {
				typ = reflect.SliceOf(typ)
				data = append(data, 0x01, 0x04)
			}
			data = append(data, 0xe1, 0x45, 'i', 't', 'e', 'm', 's', 0x01, 0x04, 0xe0)
			d := New(data)
			require.NoError(t, d.Decode(0, reflect.New(typ).Interface()))
		})
	}
}

func TestStructFieldDispatchDepthLimits(t *testing.T) {
	type leaf struct {
		U uint32 `maxminddb:"u"`
	}
	cases := []struct {
		name      string
		fieldType reflect.Type
		encoded   []byte
		extra     int // additional depth steps consumed inside the field value
	}{
		{
			name:      "dispatchFast_uint32",
			fieldType: reflect.TypeFor[uint32](),
			encoded:   []byte{0xc1, 42},
			extra:     0,
		},
		{
			name:      "dispatchString",
			fieldType: reflect.TypeFor[string](),
			encoded:   []byte{0x42, 'h', 'i'},
			extra:     0,
		},
		{
			name:      "dispatchPlain_int16",
			fieldType: reflect.TypeFor[int16](),
			encoded:   []byte{0x01, 0x01, 7},
			extra:     0,
		},
		{
			name:      "dispatchUnmarshaler_any",
			fieldType: reflect.TypeFor[any](),
			encoded:   []byte{0xc1, 42},
			extra:     0,
		},
		{
			name:      "dispatchStruct_nonempty",
			fieldType: reflect.TypeFor[leaf](),
			encoded:   []byte{0xe1, 0x41, 'u', 0xc1, 7},
			extra:     1,
		},
		{
			name:      "dispatchPointerStruct_nonempty",
			fieldType: reflect.TypeFor[*leaf](),
			encoded:   []byte{0xe1, 0x41, 'u', 0xc1, 7},
			extra:     1,
		},
		{
			name:      "dispatchSlice_nonempty",
			fieldType: reflect.TypeFor[[]uint32](),
			encoded:   []byte{0x01, 0x04, 0xc1, 7},
			extra:     1,
		},
	}

	for _, tc := range cases {
		for _, fieldDepth := range []int{510, 511, 512, 513, 514} {
			t.Run(fmt.Sprintf("%s/%d", tc.name, fieldDepth), func(t *testing.T) {
				typ := reflect.StructOf([]reflect.StructField{
					{
						Name: "V",
						Type: tc.fieldType,
						Tag:  `maxminddb:"v"`,
					},
				})
				// Wrap in (fieldDepth - 1) outer 1-element slices so the struct map
				// is entered at depth (fieldDepth - 1) and its field V is decoded at
				// depth == fieldDepth.
				data := make([]byte, 0, fieldDepth*2+16)
				for range fieldDepth - 1 {
					typ = reflect.SliceOf(typ)
					data = append(data, 0x01, 0x04)
				}
				data = append(data, 0xe1, 0x41, 'v')
				data = append(data, tc.encoded...)

				d := New(data)
				err := d.Decode(0, reflect.New(typ).Interface())
				if fieldDepth+tc.extra <= maximumDataStructureDepth {
					require.NoError(t, err, "fieldDepth=%d extra=%d", fieldDepth, tc.extra)
				} else {
					require.ErrorContains(
						t,
						err,
						"exceeded maximum data structure depth",
						"fieldDepth=%d extra=%d",
						fieldDepth,
						tc.extra,
					)
				}
			})
		}
	}
}

func TestContainerValueDepthLimits(t *testing.T) {
	cases := []struct {
		name    string
		want    any
		encoded []byte
	}{
		{
			name:    "slice",
			want:    []uint32{42},
			encoded: []byte{0x01, 0x04, 0xc1, 42},
		},
		{
			name:    "map",
			want:    map[string]string{"v": "hi"},
			encoded: []byte{0xe1, 0x41, 'v', 0x42, 'h', 'i'},
		},
	}
	for _, tc := range cases {
		for _, valueDepth := range []int{510, 511, 512, 513, 514} {
			t.Run(fmt.Sprintf("%s/%d", tc.name, valueDepth), func(t *testing.T) {
				typ := reflect.TypeOf(tc.want)
				data := make([]byte, 0, valueDepth*2+len(tc.encoded))
				for range valueDepth - 1 {
					typ = reflect.SliceOf(typ)
					data = append(data, 0x01, 0x04)
				}
				data = append(data, tc.encoded...)
				d := New(data)
				result := reflect.New(typ)
				err := d.Decode(0, result.Interface())
				if valueDepth > maximumDataStructureDepth {
					require.ErrorContains(t, err, "exceeded maximum data structure depth")
					return
				}
				require.NoError(t, err)
				value := result.Elem()
				for range valueDepth - 1 {
					value = value.Index(0)
				}
				require.Equal(t, tc.want, value.Interface())
			})
		}
	}
}

func TestDecodeAllocatesTopLevelPointerTarget(t *testing.T) {
	inputBytes, err := hex.DecodeString("43466f6f")
	require.NoError(t, err)

	d := New(inputBytes)

	var result *string
	err = d.Decode(0, &result)
	require.NoError(t, err)
	require.NotNil(t, result)
	assert.Equal(t, "Foo", *result)
}

func TestDecodeDynamicScalar(t *testing.T) {
	t.Run("database pointer", func(t *testing.T) {
		d := New([]byte{
			0x20, 0x02, // pointer to offset 2
			0xc1, 0x2a, // uint32(42)
		})

		var result any
		require.NoError(t, d.Decode(0, &result))
		assert.Equal(t, uint64(42), result)
	})

	t.Run("existing interface pointer", func(t *testing.T) {
		d := New([]byte{0xc1, 0x2a})
		value := uint32(0)
		result := any(&value)

		require.NoError(t, d.Decode(0, &result))
		assert.Same(t, &value, result)
		assert.Equal(t, uint32(42), value)
	})
}

func TestIsEmptyValueAtFollowsPointers(t *testing.T) {
	d := New([]byte{
		0x20, 0x02, // pointer to offset 2
		0xe0, // empty map
	})

	empty, err := d.IsEmptyValueAt(0)
	require.NoError(t, err)
	require.True(t, empty)
}

func TestIsEmptyValueAtRejectsPointerToPointer(t *testing.T) {
	d := New([]byte{
		0x20, 0x00, // pointer to offset 0
	})

	empty, err := d.IsEmptyValueAt(0)
	require.Error(t, err)
	require.False(t, empty)
	require.ErrorContains(t, err, "invalid pointer to pointer")
}

func TestDecodeRejectsOversizedContainersBeforeAllocation(t *testing.T) {
	invalidMapKeys := make([]byte, 0, 3+512*3)
	invalidMapKeys = append(invalidMapKeys, 0xfe, 0x00, 0xe3) // map with 512 entries
	for range 512 {
		invalidMapKeys = append(invalidMapKeys,
			0x00, 0x07, // false boolean key
			0xe0, // empty map value
		)
	}

	invalidFloatSizes := make([]byte, 0, 4+1024)
	invalidFloatSizes = append(invalidFloatSizes, 0x1e, 0x04, 0x02, 0xe3) // slice with 1024 entries
	for range 1024 {
		invalidFloatSizes = append(invalidFloatSizes, 0x60) // float64 with size 0
	}

	invalidPointerTarget := make([]byte, 0, 4+5+1023)
	invalidPointerTarget = append(invalidPointerTarget,
		0x1e, 0x04, 0x02, 0xe3, // slice with 1024 entries
		0x38, 0xff, 0xff, 0xff, 0xff, // pointer outside the buffer
	)
	for range 1023 {
		invalidPointerTarget = append(invalidPointerTarget, 0xe0)
	}

	tests := []struct {
		name        string
		data        []byte
		out         any
		expectedErr string
	}{
		{
			name:        "impossible map size",
			data:        []byte{0xff, 0xff, 0xff, 0xff},
			out:         new(map[string]any),
			expectedErr: "maximum decoded record size",
		},
		{
			name:        "impossible slice size",
			data:        []byte{0x1f, 0x04, 0xff, 0xff, 0xff},
			out:         new([]any),
			expectedErr: "maximum decoded record size",
		},
		{
			name:        "invalid map key types",
			data:        invalidMapKeys,
			out:         new(map[string]any),
			expectedErr: "unexpected map key type",
		},
		{
			name:        "invalid scalar sizes",
			data:        invalidFloatSizes,
			out:         new([]any),
			expectedErr: "invalid Float64 size",
		},
		{
			name:        "invalid pointer target",
			data:        invalidPointerTarget,
			out:         new([]any),
			expectedErr: "unexpected end of database",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := NewWithoutStringCache(tt.data)
			err := d.Decode(0, tt.out)
			require.ErrorContains(t, err, tt.expectedErr)

			value := reflect.ValueOf(tt.out).Elem()
			require.True(t, value.IsNil(), "destination should not be allocated on invalid input")
		})
	}
}

func TestDecodeErrorResetsNestedPointers(t *testing.T) {
	// A string header that claims 5 bytes, with 1 byte present.
	d := NewWithoutStringCache([]byte{0x45, 'a'})
	var out ***string
	require.Error(t, d.Decode(0, &out))
	require.Nil(t, out, "destination should not be allocated on invalid input")

	var four ****string
	require.Error(t, d.Decode(0, &four))
	require.Nil(t, four, "destination should not be allocated on invalid input")
}

func TestMap(t *testing.T) {
	maps := map[string]any{
		"e0":                             map[string]any{},
		"e142656e43466f6f":               map[string]any{"en": "Foo"},
		"e242656e43466f6f427a6843e4baba": map[string]any{"en": "Foo", "zh": "人"},
		"e1446e616d65e242656e43466f6f427a6843e4baba": map[string]any{
			"name": map[string]any{"en": "Foo", "zh": "人"},
		},
		"e1496c616e677561676573020442656e427a68": map[string]any{
			"languages": []any{"en", "zh"},
		},
	}
	validateDecoding(t, maps)
}

func TestEmptyStructRejectsInvalidMapKey(t *testing.T) {
	d := New([]byte{
		0xE1, // map with one entry
		0xA0, // uint16 key
		0xA0, // uint16 value
	})

	var result struct{}
	require.ErrorContains(t, d.Decode(0, &result), "unexpected map key type: Uint16")
}

func TestDecodeStructFieldFingerprintCollisions(t *testing.T) {
	type resultType struct {
		First  string `maxminddb:"abXXyz"`
		Second string `maxminddb:"abYYyz"`
	}

	firstKey := []byte("abXXyz")
	secondKey := []byte("abYYyz")
	unknownKey := []byte("abZZyz")
	require.Equal(t, fieldKeyFingerprint(firstKey), fieldKeyFingerprint(secondKey))
	require.Equal(t, fieldKeyFingerprint(firstKey), fieldKeyFingerprint(unknownKey))

	capacity := 1 + 6 + len(firstKey) + len(secondKey) + len(unknownKey) +
		len("one") + len("two") + len("ignored")
	data := make([]byte, 1, capacity)
	data[0] = 0xe3 // map with three entries
	data = append(data, 0x46)
	data = append(data, firstKey...)
	data = append(data, 0x43, 'o', 'n', 'e')
	data = append(data, 0x46)
	data = append(data, secondKey...)
	data = append(data, 0x43, 't', 'w', 'o')
	data = append(data, 0x46)
	data = append(data, unknownKey...)
	data = append(data, 0x47, 'i', 'g', 'n', 'o', 'r', 'e', 'd')

	var result resultType
	d := NewWithoutStringCache(data)
	require.NoError(t, d.Decode(0, &result))
	require.Equal(t, resultType{First: "one", Second: "two"}, result)
}

func TestSlice(t *testing.T) {
	slice := map[string]any{
		"0004":                 []any{},
		"010443466f6f":         []any{"Foo"},
		"020443466f6f43e4baba": []any{"Foo", "人"},
	}
	validateDecoding(t, slice)
}

func TestDecodeSliceClearsReusedElements(t *testing.T) {
	type item struct {
		Name  string `maxminddb:"name"`
		Extra string `maxminddb:"extra"`
	}
	type record struct {
		Items []item `maxminddb:"items"`
	}

	firstData := []byte{
		0xe1,
		0x45, 'i', 't', 'e', 'm', 's',
		0x01, 0x04,
		0xe2,
		0x44, 'n', 'a', 'm', 'e',
		0x43, 'o', 'l', 'd',
		0x45, 'e', 'x', 't', 'r', 'a',
		0x45, 's', 't', 'a', 'l', 'e',
	}
	secondData := []byte{
		0xe1,
		0x45, 'i', 't', 'e', 'm', 's',
		0x01, 0x04,
		0xe1,
		0x44, 'n', 'a', 'm', 'e',
		0x43, 'n', 'e', 'w',
	}

	var result record
	firstDecoder := New(firstData)
	require.NoError(t, firstDecoder.Decode(0, &result))
	require.Equal(t, []item{{Name: "old", Extra: "stale"}}, result.Items)

	secondDecoder := New(secondData)
	require.NoError(t, secondDecoder.Decode(0, &result))
	require.Equal(t, []item{{Name: "new"}}, result.Items)
}

// TestDecodeSliceClearsTailReferences exercises the second Clear in
// decodeSlice (the tail clear when the new slice is shorter than the
// previous one). When the element type holds reference fields like maps,
// failing to clear the tail would leak those references via the reused
// backing array, defeating the GC.
func TestDecodeSliceClearsTailReferences(t *testing.T) {
	type item struct {
		Name string            `maxminddb:"name"`
		Tags map[string]string `maxminddb:"tags"`
	}
	type record struct {
		Items []item `maxminddb:"items"`
	}

	// Two elements, each carrying a tags map.
	firstData := []byte{
		0xe1,
		0x45, 'i', 't', 'e', 'm', 's',
		0x02, 0x04,
		0xe2,
		0x44, 'n', 'a', 'm', 'e',
		0x43, 'o', 'n', 'e',
		0x44, 't', 'a', 'g', 's',
		0xe1,
		0x41, 'a', 0x41, 'b',
		0xe2,
		0x44, 'n', 'a', 'm', 'e',
		0x43, 't', 'w', 'o',
		0x44, 't', 'a', 'g', 's',
		0xe1,
		0x41, 'c', 0x41, 'd',
	}
	// One element, no tags.
	secondData := []byte{
		0xe1,
		0x45, 'i', 't', 'e', 'm', 's',
		0x01, 0x04,
		0xe1,
		0x44, 'n', 'a', 'm', 'e',
		0x43, 'n', 'e', 'w',
	}

	var result record
	firstDecoder := New(firstData)
	require.NoError(t, firstDecoder.Decode(0, &result))
	require.Len(t, result.Items, 2)
	require.Equal(t, map[string]string{"a": "b"}, result.Items[0].Tags)
	require.Equal(t, map[string]string{"c": "d"}, result.Items[1].Tags)

	capBefore := cap(result.Items)
	require.GreaterOrEqual(t, capBefore, 2,
		"setup requires cap >= 2 so the second decode reuses the backing array")

	secondDecoder := New(secondData)
	require.NoError(t, secondDecoder.Decode(0, &result))
	require.Equal(t, []item{{Name: "new"}}, result.Items)

	full := result.Items[:capBefore]
	require.Nil(t, full[1].Tags,
		"hidden tail element's map reference must be cleared (GC)")
	require.Empty(t, full[1].Name,
		"hidden tail element's string field must be cleared")
}

// TestDecodeSliceClearsTailPointers is the pointer-element analog of
// TestDecodeSliceClearsTailReferences. For []*T the slice element IS the
// GC root, so the tail-clear path at reflection.go:797-813 is what makes
// the previously-held element reclaimable. A regression that only cleared
// [0:sliceLen] would leave the *T at the hidden index pointing at the
// old object — invisible to a value-element test but caught here.
func TestDecodeSliceClearsTailPointers(t *testing.T) {
	type item struct {
		Name string `maxminddb:"name"`
	}
	type record struct {
		Items []*item `maxminddb:"items"`
	}

	// Two-element slice: [{Name:"one"}, {Name:"two"}].
	firstData := []byte{
		0xe1,
		0x45, 'i', 't', 'e', 'm', 's',
		0x02, 0x04,
		0xe1,
		0x44, 'n', 'a', 'm', 'e',
		0x43, 'o', 'n', 'e',
		0xe1,
		0x44, 'n', 'a', 'm', 'e',
		0x43, 't', 'w', 'o',
	}
	// One-element slice: [{Name:"new"}].
	secondData := []byte{
		0xe1,
		0x45, 'i', 't', 'e', 'm', 's',
		0x01, 0x04,
		0xe1,
		0x44, 'n', 'a', 'm', 'e',
		0x43, 'n', 'e', 'w',
	}

	var result record
	firstDecoder := New(firstData)
	require.NoError(t, firstDecoder.Decode(0, &result))
	require.Len(t, result.Items, 2)
	require.NotNil(t, result.Items[0])
	require.NotNil(t, result.Items[1])
	require.Equal(t, "one", result.Items[0].Name)
	require.Equal(t, "two", result.Items[1].Name)

	capBefore := cap(result.Items)
	require.GreaterOrEqual(t, capBefore, 2,
		"setup requires cap >= 2 so the second decode reuses the backing array")

	secondDecoder := New(secondData)
	require.NoError(t, secondDecoder.Decode(0, &result))
	require.Len(t, result.Items, 1)
	require.NotNil(t, result.Items[0])
	require.Equal(t, "new", result.Items[0].Name)

	full := result.Items[:capBefore]
	require.Nil(t, full[1],
		"hidden tail's *item pointer must be cleared so the previously-held element is GC-eligible")
}

// TestDecodeSliceReusesBackingArray confirms the perf invariant of the
// reuse path: a second decode into the same destination must reuse the
// existing backing array rather than allocate fresh. The sibling
// TestDecodeSliceClears* tests cover the safety properties of reuse;
// this test guards against a regression that would silently allocate.
func TestDecodeSliceReusesBackingArray(t *testing.T) {
	type record struct {
		Items []string `maxminddb:"items"`
	}

	// Map {items: ["aa", "bb", "cc"]}
	data := []byte{
		0xe1,
		0x45, 'i', 't', 'e', 'm', 's',
		0x03, 0x04,
		0x42, 'a', 'a',
		0x42, 'b', 'b',
		0x42, 'c', 'c',
	}

	var result record
	first := New(data)
	require.NoError(t, first.Decode(0, &result))
	require.Equal(t, []string{"aa", "bb", "cc"}, result.Items)

	//nolint:gosec // test only
	firstData := unsafe.SliceData(result.Items)
	firstCap := cap(result.Items)

	second := New(data)
	require.NoError(t, second.Decode(0, &result))
	require.Equal(t, []string{"aa", "bb", "cc"}, result.Items)
	require.Equal(t, firstCap, cap(result.Items),
		"capacity should not change on identical second decode")
	require.Same(t, firstData,
		//nolint:gosec // test only
		unsafe.SliceData(result.Items),
		"second decode must reuse the existing backing array")
}

var testStrings = makeTestStrings()

func makeTestStrings() map[string]any {
	str := map[string]any{
		"40":       "",
		"4131":     "1",
		"43E4BABA": "人",
		"5b313233343536373839303132333435363738393031323334353637":         "123456789012345678901234567",
		"5c31323334353637383930313233343536373839303132333435363738":       "1234567890123456789012345678",
		"5d003132333435363738393031323334353637383930313233343536373839":   "12345678901234567890123456789",
		"5d01313233343536373839303132333435363738393031323334353637383930": "123456789012345678901234567890",
	}

	for k, v := range map[string]int{"5e00d7": 500, "5e06b3": 2000, "5f001053": 70000} {
		key := k + strings.Repeat("78", v)
		str[key] = strings.Repeat("x", v)
	}

	return str
}

func TestString(t *testing.T) {
	validateDecoding(t, testStrings)
}

func TestByte(t *testing.T) {
	b := make(map[string]any)
	for key, val := range testStrings {
		oldCtrl, err := hex.DecodeString(key[0:2])
		require.NoError(t, err)
		newCtrl := []byte{oldCtrl[0] ^ 0xc0}
		key = strings.Replace(key, hex.EncodeToString(oldCtrl), hex.EncodeToString(newCtrl), 1)
		b[key] = []byte(val.(string))
	}

	validateDecoding(t, b)
}

func TestUint16(t *testing.T) {
	uint16s := map[string]any{
		"a0":     uint64(0),
		"a1ff":   uint64(255),
		"a201f4": uint64(500),
		"a22a78": uint64(10872),
		"a2ffff": uint64(65535),
	}
	validateDecoding(t, uint16s)
}

func TestUint32(t *testing.T) {
	uint32s := map[string]any{
		"c0":         uint64(0),
		"c1ff":       uint64(255),
		"c201f4":     uint64(500),
		"c22a78":     uint64(10872),
		"c2ffff":     uint64(65535),
		"c3ffffff":   uint64(16777215),
		"c4ffffffff": uint64(4294967295),
	}
	validateDecoding(t, uint32s)
}

func TestUint64(t *testing.T) {
	ctrlByte := "02"
	bits := uint64(64)

	uints := map[string]any{
		"00" + ctrlByte:          uint64(0),
		"02" + ctrlByte + "01f4": uint64(500),
		"02" + ctrlByte + "2a78": uint64(10872),
	}
	for i := uint64(0); i <= bits/8; i++ {
		expected := uint64((1 << (8 * i)) - 1)

		input := hex.EncodeToString([]byte{byte(i)}) + ctrlByte + strings.Repeat("ff", int(i))
		uints[input] = expected
	}

	validateDecoding(t, uints)
}

// Dedup with above somehow.
func TestUint128(t *testing.T) {
	ctrlByte := "03"
	bits := uint(128)

	uints := map[string]any{
		"00" + ctrlByte:          big.NewInt(0),
		"02" + ctrlByte + "01f4": big.NewInt(500),
		"02" + ctrlByte + "2a78": big.NewInt(10872),
	}
	for i := uint(1); i <= bits/8; i++ {
		expected := powBigInt(big.NewInt(2), 8*i)
		expected = expected.Sub(expected, big.NewInt(1))
		input := hex.EncodeToString([]byte{byte(i)}) + ctrlByte + strings.Repeat("ff", int(i))

		uints[input] = expected
	}

	validateDecoding(t, uints)
}

// No pow or bit shifting for big int, apparently :-(
// This is _not_ meant to be a comprehensive power function.
func powBigInt(bi *big.Int, pow uint) *big.Int {
	newInt := big.NewInt(1)
	for range pow {
		newInt.Mul(newInt, bi)
	}
	return newInt
}

func validateDecoding(t *testing.T, tests map[string]any) {
	for inputStr, expected := range tests {
		inputBytes, err := hex.DecodeString(inputStr)
		require.NoError(t, err)
		d := New(inputBytes)

		var result any
		err = d.Decode(0, &result)
		require.NoError(t, err)

		if !reflect.DeepEqual(result, expected) {
			// A big case statement would produce nicer errors
			t.Errorf("Output was incorrect: %s  %s", inputStr, expected)
		}
	}
}

func TestPointers(t *testing.T) {
	bytes, err := os.ReadFile(testFile("maps-with-pointers.raw"))
	require.NoError(t, err)
	d := New(bytes)

	expected := map[uint]map[string]string{
		0:  {"long_key": "long_value1"},
		22: {"long_key": "long_value2"},
		37: {"long_key2": "long_value1"},
		50: {"long_key2": "long_value2"},
		55: {"long_key": "long_value1"},
		57: {"long_key2": "long_value2"},
	}

	for offset, expectedValue := range expected {
		var actual map[string]string
		err := d.Decode(offset, &actual)
		require.NoError(t, err)
		if !reflect.DeepEqual(actual, expectedValue) {
			t.Errorf("Decode for pointer at %d failed", offset)
		}
	}
}

func TestOversizedPointerReturnsError(t *testing.T) {
	d := New([]byte{
		0x38,                   // pointer with 4-byte payload
		0xff, 0xff, 0xff, 0xff, // offset math overflows int on 32-bit
	})

	var result any
	var err error
	require.NotPanics(t, func() {
		err = d.Decode(0, &result)
	})
	require.ErrorContains(t, err, "unexpected end of database")
}

func testFile(file string) string {
	return filepath.Join("..", "..", "testdata", "test-data", file)
}

func TestFieldInfoMatchesKey(t *testing.T) {
	// A zero-value fieldInfo (without initKeyMatcher) must safely fall back to
	// string comparison without panicking on empty or non-empty keys.
	var zeroInfo fieldInfo
	require.True(t, zeroInfo.matchesKey([]byte{}))
	require.False(t, zeroInfo.matchesKey([]byte("a")))
	require.False(t, zeroInfo.matchesKey([]byte("city")))

	uninitializedNamed := fieldInfo{name: "city"}
	require.True(t, uninitializedNamed.matchesKey([]byte("city")))
	require.False(t, uninitializedNamed.matchesKey([]byte{}))
	require.False(t, uninitializedNamed.matchesKey([]byte("town")))

	keys := []string{
		"",
		"a",
		"en",
		"iso",
		"city",
		"names",
		"postal",
		"country",
		"location",
		"continent",
		"geoname_id",
		"subdivisions",
		"accuracy_radius",
		"sixteen_byte_key",
		"seventeen_byte_ky",
		"registered_country",
		"represented_country",
		"is_in_european_union",
		"is_satellite_provider",
		"twenty_four_byte_key_val",
		"twenty_five_byte_key_name",
		"very_long_struct_field_name_exceeding_twenty_four_bytes",
	}

	for _, name := range keys {
		info := &fieldInfo{name: name}
		info.initKeyMatcher()

		require.True(t, info.matchesKey([]byte(name)), "expected match for %q", name)

		// Mismatched lengths must never match.
		require.False(t, info.matchesKey([]byte(name+"x")))
		if name != "" {
			require.False(t, info.matchesKey([]byte(name[:len(name)-1])))
		}

		// Any single-byte mutation at any position must not match.
		for i := range len(name) {
			mutated := []byte(name)
			mutated[i] ^= 0x01
			require.False(
				t,
				info.matchesKey(mutated),
				"expected mismatch for %q mutated at index %d",
				name,
				i,
			)
		}
	}
}

func TestStructDecodeAllKeyLengthsAndPointerSlices(t *testing.T) {
	type item struct {
		Name string   `maxminddb:"name"`
		Code *uint32  `maxminddb:"code"`
		Rate *float64 `maxminddb:"rate"`
	}
	type record struct {
		K1     string  `maxminddb:"a"`
		K2     string  `maxminddb:"en"`
		K3     string  `maxminddb:"iso"`
		K4     string  `maxminddb:"city"`
		K5     string  `maxminddb:"names"`
		K8     string  `maxminddb:"location"`
		K16    string  `maxminddb:"sixteen_byte_key"`
		K20    string  `maxminddb:"is_in_european_union"`
		K24    string  `maxminddb:"twenty_four_byte_key_val"`
		K28    string  `maxminddb:"twenty_eight_byte_field_name"`
		Items  []item  `maxminddb:"items"`
		PtrVal *uint16 `maxminddb:"ptr_val"`
	}

	encodeKey := func(s string) []byte {
		n := len(s)
		out := make([]byte, 0, 1+n)
		out = append(out, byte(2<<5|n))
		return append(out, s...)
	}

	buf := make([]byte, 0, 256)
	// At offset 0: target of pointer for PtrVal (uint16 = 42) and target of pointer for Items slice.
	ptrUint16Offset := len(buf)
	buf = append(buf, 0xa1, 42) // uint16(42)

	ptrSliceOffset := len(buf)
	// Slice of 1 item map: {"name": "ok", "code": uint32(7), "rate": float64(1.5)}
	buf = append(buf, 0x01, 0x04) // extended type 11 (slice), size 1
	buf = append(buf, 0xe3)       // map of 3 entries
	buf = append(buf, encodeKey("name")...)
	buf = append(buf, encodeKey("ok")...)
	buf = append(buf, encodeKey("code")...)
	buf = append(buf, 0xc1, 7) // uint32(7)
	buf = append(buf, encodeKey("rate")...)
	buf = append(buf, 0x68, 0x3f, 0xf8, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00) // float64(1.5)

	rootOffset := uint(len(buf))
	buf = append(buf, 0xec) // map of 12 entries
	pairs := [][2]string{
		{"a", "v1"},
		{"en", "v2"},
		{"iso", "v3"},
		{"city", "v4"},
		{"names", "v5"},
		{"location", "v8"},
		{"sixteen_byte_key", "v16"},
		{"is_in_european_union", "v20"},
		{"twenty_four_byte_key_val", "v24"},
		{"twenty_eight_byte_field_name", "v28"},
	}
	for _, p := range pairs {
		buf = append(buf, encodeKey(p[0])...)
		buf = append(buf, encodeKey(p[1])...)
	}
	// "items" -> pointer to ptrSliceOffset
	buf = append(buf, encodeKey("items")...)
	buf = append(buf, 0x20, byte(ptrSliceOffset))
	// "ptr_val" -> pointer to ptrUint16Offset
	buf = append(buf, encodeKey("ptr_val")...)
	buf = append(buf, 0x20, byte(ptrUint16Offset))

	d := New(buf)
	var got record
	require.NoError(t, d.Decode(rootOffset, &got))
	require.Equal(t, "v1", got.K1)
	require.Equal(t, "v2", got.K2)
	require.Equal(t, "v3", got.K3)
	require.Equal(t, "v4", got.K4)
	require.Equal(t, "v5", got.K5)
	require.Equal(t, "v8", got.K8)
	require.Equal(t, "v16", got.K16)
	require.Equal(t, "v20", got.K20)
	require.Equal(t, "v24", got.K24)
	require.Equal(t, "v28", got.K28)
	require.NotNil(t, got.PtrVal)
	require.Equal(t, uint16(42), *got.PtrVal)
	require.Len(t, got.Items, 1)
	require.Equal(t, "ok", got.Items[0].Name)
	require.NotNil(t, got.Items[0].Code)
	require.Equal(t, uint32(7), *got.Items[0].Code)
	require.NotNil(t, got.Items[0].Rate)
	require.InEpsilon(t, 1.5, *got.Items[0].Rate, 1e-9)

	// Change pointer values so decoding into reused storage must overwrite them.
	*got.PtrVal = 0
	*got.Items[0].Code = 0
	*got.Items[0].Rate = 0
	require.NoError(t, d.Decode(rootOffset, &got))
	require.Equal(t, "v28", got.K28)
	require.NotNil(t, got.PtrVal)
	require.Equal(t, uint16(42), *got.PtrVal)
	require.Len(t, got.Items, 1)
	require.Equal(t, "ok", got.Items[0].Name)
	require.NotNil(t, got.Items[0].Code)
	require.Equal(t, uint32(7), *got.Items[0].Code)
	require.NotNil(t, got.Items[0].Rate)
	require.InEpsilon(t, 1.5, *got.Items[0].Rate, 1e-9)

	// Embedded pointer struct with dispatchFast fields (uint16 pointer and uint32).
	type EmbeddedFast struct {
		PtrVal *uint16 `maxminddb:"ptr_val"`
	}
	type recordWithEmbeddedFast struct {
		*EmbeddedFast

		K4 string `maxminddb:"city"`
	}
	var gotEmbedded recordWithEmbeddedFast
	require.NoError(t, d.Decode(rootOffset, &gotEmbedded))
	require.Equal(t, "v4", gotEmbedded.K4)
	require.NotNil(t, gotEmbedded.EmbeddedFast)
	require.NotNil(t, gotEmbedded.PtrVal)
	require.Equal(t, uint16(42), *gotEmbedded.PtrVal)
}

func TestRejectRepeatedMetadataKeys(t *testing.T) {
	// A map of keyCount keys has more keys than the on-stack key array
	// holds.
	const keyCount = 40
	makeMapOf := func(count int, lastKey string) []byte {
		buf := mapHeader(count)
		for i := range count - 1 {
			buf = append(buf, encodedString(fmt.Sprintf("key%d", i))...)
			buf = append(buf, 0xa0)
		}
		buf = append(buf, encodedString(lastKey)...)
		return append(buf, 0xa0)
	}
	makeMap := func(lastKey string) []byte { return makeMapOf(keyCount, lastKey) }
	withDescription := func(descriptions ...[]byte) []byte {
		buf := mapHeader(len(descriptions))
		for _, description := range descriptions {
			buf = append(buf, encodedString("description")...)
			buf = append(buf, description...)
		}
		return buf
	}
	longKey := strings.Repeat("k", 100)
	longKeyField := append([]byte{0x5d, byte(len(longKey) - 29)}, longKey...)
	// The root is a pointer to a map at the end of the buffer. The map has 3
	// keys that point to one string of 1 MiB at offset 5. The resolved keys
	// are more than the 2 MiB budget.
	const sharedKeyLen = 1 << 20
	sharedKeyMap := 5 + 4 + sharedKeyLen
	sharedKeys := []byte{0x38}
	sharedKeys = binary.BigEndian.AppendUint32(sharedKeys, uint32(sharedKeyMap))
	encodedLen := sharedKeyLen - 65821
	sharedKeys = append(
		sharedKeys,
		0x5f, byte(encodedLen>>16), byte(encodedLen>>8), byte(encodedLen),
	)
	sharedKeys = append(sharedKeys, make([]byte, sharedKeyLen)...)
	sharedKeys = append(sharedKeys, mapHeader(3)...)
	for range 3 {
		sharedKeys = append(sharedKeys, ptr(5)...)
		sharedKeys = append(sharedKeys, 0xa0)
	}

	tests := []struct {
		name           string
		buffer         []byte
		descriptionLen int
		wantErr        string
	}{
		{name: "distinct keys", buffer: makeMap("last")},
		// Keys in ascending order skip the sort.
		{name: "few distinct keys", buffer: makeMapOf(9, "last")},
		// "aaa" is out of order after "key7", so the check sorts the keys.
		{name: "distinct keys out of order", buffer: makeMapOf(9, "aaa")},
		{
			name:    "one of few keys repeated",
			buffer:  makeMapOf(9, "key3"),
			wantErr: `repeated key "key3" in the metadata map`,
		},
		{
			name:    "last two keys equal",
			buffer:  makeMapOf(9, "key7"),
			wantErr: `repeated key "key7" in the metadata map`,
		},
		{
			// The error names the lowest repeated key, not the first
			// repeat in the map.
			name: "two repeated keys",
			buffer: slices.Concat(
				mapHeader(4),
				encodedString("b"), []byte{0xa0}, encodedString("b"), []byte{0xa0},
				encodedString("a"), []byte{0xa0}, encodedString("a"), []byte{0xa0},
			),
			wantErr: `repeated key "a" in the metadata map`,
		},
		{
			name:    "repeated key",
			buffer:  makeMap("key3"),
			wantErr: `repeated key "key3" in the metadata map`,
		},
		{
			name: "long repeated key",
			buffer: slices.Concat(
				mapHeader(2), longKeyField, []byte{0xa0}, longKeyField, []byte{0xa0},
			),
			wantErr: `repeated key of 100 bytes that starts with "` + longKey[:64] +
				`" in the metadata map`,
		},
		{
			name:           "distinct description keys",
			buffer:         withDescription(makeMap("last")),
			descriptionLen: keyCount,
		},
		{
			name:           "repeated description key",
			buffer:         withDescription(makeMap("key3")),
			descriptionLen: keyCount - 1,
			wantErr:        `repeated key "key3" in the metadata description map`,
		},
		{
			// The decoder merges the 2 maps, so the decoded length does not
			// match either of them.
			name:           "repeated description",
			buffer:         withDescription(makeMap("last"), makeMap("other")),
			descriptionLen: keyCount + 1,
			wantErr:        `repeated key "description" in the metadata map`,
		},
		{
			name:    "keys over the budget",
			buffer:  sharedKeys,
			wantErr: "exceeded maximum decoded record size",
		},
		{
			name:    "not a map",
			buffer:  encodedString("x"),
			wantErr: "unexpected kind String, expected Map",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			d := New(test.buffer)
			err := d.RejectRepeatedMetadataKeys(test.descriptionLen)
			if test.wantErr == "" {
				require.NoError(t, err)
				return
			}
			require.ErrorContains(t, err, test.wantErr)
		})
	}

	// A description map with more keys than the key array holds must not
	// make the check allocate.
	d := New(withDescription(makeMap("last")))
	allocs := testing.AllocsPerRun(100, func() {
		if err := d.RejectRepeatedMetadataKeys(keyCount); err != nil {
			t.Fatal(err)
		}
	})
	require.Zero(t, allocs)
}

func TestUnmarshalMethodNames(t *testing.T) {
	// MethodByName with a constant keeps the linker able to drop unused
	// methods from this test binary, as in a client.
	_, ok := unmarshalerType.MethodByName(unmarshalMethod)
	require.True(t, ok)
	_, ok = cursorUnmarshalerType.MethodByName(cursorUnmarshalMethod)
	require.True(t, ok)
}

func TestPredeclaredTypes(t *testing.T) {
	for kind, typ := range predeclaredTypes {
		if typ == nil {
			continue
		}
		require.Equal(t, reflect.Kind(kind), typ.Kind())
		require.Empty(t, typ.PkgPath())
		require.True(t, isPredeclared(typ, typ.Kind()))
	}

	// A missing entry costs speed only, so no other test fails for it.
	for _, typ := range []reflect.Type{
		reflect.TypeFor[bool](),
		reflect.TypeFor[int](),
		reflect.TypeFor[int8](),
		reflect.TypeFor[int16](),
		reflect.TypeFor[int32](),
		reflect.TypeFor[int64](),
		reflect.TypeFor[uint](),
		reflect.TypeFor[uint8](),
		reflect.TypeFor[uint16](),
		reflect.TypeFor[uint32](),
		reflect.TypeFor[uint64](),
		reflect.TypeFor[uintptr](),
		reflect.TypeFor[float32](),
		reflect.TypeFor[float64](),
		reflect.TypeFor[string](),
	} {
		require.True(t, hasNoUnmarshaler(typ, typ.Kind()), typ.String())
	}

	type named uint64
	namedType := reflect.TypeFor[named]()
	require.False(t, isPredeclared(namedType, namedType.Kind()))
	require.False(t, isPredeclared(sliceType, sliceType.Kind()))
	require.False(t, hasNoUnmarshaler(namedType, namedType.Kind()))
	require.True(t, hasNoUnmarshaler(reflect.TypeFor[any](), reflect.Interface))
	// UnsafePointer is past the end of the table.
	require.False(t, isPredeclared(reflect.TypeFor[unsafe.Pointer](), reflect.UnsafePointer))
}
