package decoder

import (
	"fmt"
	"reflect"
	"testing"

	"github.com/stretchr/testify/require"
)

type (
	selfPointer    *selfPointer
	mutualPointerA *mutualPointerB
	mutualPointerB *mutualPointerA
)

func TestDecodeSelfReferentialDestination(t *testing.T) {
	const wantErr = "more than 100 levels of pointer indirection"

	str := []byte{0x41, 'x'}
	strMap := []byte{0xe1, 0x41, 'f', 0x41, 'x'}
	strSlice := []byte{0x01, 0x04, 0x41, 'x'}

	tests := []struct {
		name string
		data []byte
		dest func() any
	}{
		{
			name: "interface holds a pointer to itself",
			data: str,
			dest: func() any {
				var v any
				v = &v
				return &v
			},
		},
		{
			name: "two interfaces hold pointers to each other",
			data: str,
			dest: func() any {
				var a, b any
				a = &b
				b = &a
				return &a
			},
		},
		{
			name: "nil pointer type that points to itself",
			data: str,
			dest: func() any { return new(selfPointer) },
		},
		{
			name: "pointer value that points to itself",
			data: str,
			dest: func() any {
				var p selfPointer
				p = &p
				return &p
			},
		},
		{
			name: "pointer types that point to each other",
			data: str,
			dest: func() any { return new(mutualPointerA) },
		},
		{
			name: "struct field",
			data: strMap,
			dest: func() any {
				return &struct {
					F selfPointer `maxminddb:"f"`
				}{}
			},
		},
		{
			name: "struct field that points to itself",
			data: strMap,
			dest: func() any {
				v := &struct {
					F selfPointer `maxminddb:"f"`
				}{}
				v.F = &v.F
				return v
			},
		},
		{
			name: "interface struct field that holds a pointer to itself",
			data: strMap,
			dest: func() any {
				v := &struct {
					F any `maxminddb:"f"`
				}{}
				v.F = &v.F
				return v
			},
		},
		{
			name: "map value",
			data: strMap,
			dest: func() any { return &map[string]selfPointer{} },
		},
		{
			name: "slice element",
			data: strSlice,
			dest: func() any { return &[]selfPointer{} },
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			for _, newDecoder := range []func([]byte) ReflectionDecoder{New, NewWithoutStringCache} {
				d := newDecoder(test.data)
				require.ErrorContains(t, d.Decode(0, test.dest()), wantErr)
			}
		})
	}
}

func TestDecodeSelfReferentialDestinationRollsBackAllocations(t *testing.T) {
	var p selfPointer
	d := New([]byte{0x41, 'x'})
	require.Error(t, d.Decode(0, &p))
	require.Nil(t, p)
}

func TestDecodePointerIndirectionLimit(t *testing.T) {
	const wantErr = "more than 100 levels of pointer indirection"

	str := []byte{0x41, 'x'}
	strMap := []byte{0xe1, 0x41, 'f', 0x41, 'x'}

	for _, layers := range []int{maxPointerIndirection, maxPointerIndirection + 1} {
		valueType := pointerChainType(layers)
		structType := reflect.StructOf([]reflect.StructField{
			{Name: "F", Type: valueType, Tag: `maxminddb:"f"`},
		})
		maxSizeType := reflect.StructOf([]reflect.StructField{
			{Name: "F", Type: valueType, Tag: `maxminddb:"f,maxsize:10"`},
			{Name: "Name", Type: reflect.TypeFor[string](), Tag: `maxminddb:"name"`},
		})

		tests := []struct {
			name  string
			data  []byte
			dest  reflect.Value
			value func(reflect.Value) reflect.Value
		}{
			{
				name:  "root",
				data:  str,
				dest:  reflect.New(valueType),
				value: reflect.Value.Elem,
			},
			{
				name:  "struct field",
				data:  strMap,
				dest:  reflect.New(structType),
				value: func(v reflect.Value) reflect.Value { return v.Elem().Field(0) },
			},
			{
				name:  "struct field with maxsize",
				data:  strMap,
				dest:  reflect.New(maxSizeType),
				value: func(v reflect.Value) reflect.Value { return v.Elem().Field(0) },
			},
		}

		for _, test := range tests {
			t.Run(fmt.Sprintf("%s/%d", test.name, layers), func(t *testing.T) {
				d := New(test.data)
				err := d.Decode(0, test.dest.Interface())
				if layers > maxPointerIndirection {
					require.ErrorContains(t, err, wantErr)
					return
				}
				require.NoError(t, err)
				value := test.value(test.dest)
				for range layers {
					value = value.Elem()
				}
				require.Equal(t, "x", value.String())
			})
		}

		// A record without the key for the field decodes, whatever the
		// number of pointer layers.
		t.Run(fmt.Sprintf("absent struct field with maxsize/%d", layers), func(t *testing.T) {
			dest := reflect.New(maxSizeType)
			d := New([]byte{0xe1, 0x44, 'n', 'a', 'm', 'e', 0x41, 'x'})
			require.NoError(t, d.Decode(0, dest.Interface()))
			require.True(t, dest.Elem().Field(0).IsNil())
			require.Equal(t, "x", dest.Elem().Field(1).String())
		})
	}
}

// pointerChainType returns a string type behind the given number of pointer
// layers.
func pointerChainType(layers int) reflect.Type {
	t := reflect.TypeFor[string]()
	for range layers {
		t = reflect.PointerTo(t)
	}
	return t
}
