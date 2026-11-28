package decoder

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func BenchmarkBudgetedSkipInlineMap(b *testing.B) {
	// A small inline names map with pointer-backed values, as found in
	// fields omitted from a partial City destination.
	base := NewWithoutStringCache([]byte{
		0xe2, 0x42, 'e', 'n', 0x20, 0xff,
		0x42, 'f', 'r', 0x20, 0xff,
	})
	b.ReportAllocs()
	for b.Loop() {
		d := newBudgetedDecoder(&base)
		var err error
		cursorSizeSink, err = d.nextValueOffsetBudgetedSlow(0, 1)
		if err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkSkipUnknownFields decodes a record that has one known field and
// five unknown fields. Three unknown values are scalars, one is a map, and
// one is an array. The cursor case skips the same way a generated decoder does.
func BenchmarkSkipUnknownFields(b *testing.B) {
	data := []byte{
		0xe6,
		0x41, 'a', 0x41, 'x',
		0x41, 'b', 0xc4, 1, 2, 3, 4,
		0x41, 'c', 0x68, 0, 0, 0, 0, 0, 0, 0, 0,
		0x41, 'd', 1, 7,
		0x41, 'e', 0xe2, 0x42, 'e', 'n', 0x42, 'e', 'n', 0x42, 'i', 'd', 0xa2, 1, 2,
		0x41, 'f', 2, 4, 0xc4, 1, 2, 3, 4, 8, 2, 1, 2, 3, 4, 5, 6, 7, 8,
	}
	b.Run("reflection", func(b *testing.B) {
		d := New(data)
		var result struct {
			A string `maxminddb:"a"`
		}
		b.ReportAllocs()
		for b.Loop() {
			if err := d.Decode(0, &result); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("cursor", func(b *testing.B) {
		decoder := NewDecoder(NewDataDecoder(data), 0)
		b.ReportAllocs()
		for b.Loop() {
			entries, err := decoder.Cursor().Map()
			if err != nil {
				b.Fatal(err)
			}
			var next Cursor
			for {
				key, value, ok := entries.Next(next)
				if !ok {
					break
				}
				if string(key) == "a" {
					_, next, err = value.ReadString()
				} else {
					next, err = value.Skip()
				}
				if err != nil {
					b.Fatal(err)
				}
			}
			if _, err := entries.End(); err != nil {
				b.Fatal(err)
			}
		}
	})
}

func TestBudgetedSkipHeaders(t *testing.T) {
	for _, tt := range []struct {
		name     string
		data     []byte
		children uint32
	}{
		{"compact string", stringLeaf(28), 0},
		{"extended string", stringLeaf(29), 0},
		{"bytes", bytesLeaf(28), 0},
		{"uint16", []byte{0xa2, 1, 2}, 0},
		{"uint32", []byte{0xc4, 1, 2, 3, 4}, 0},
		{"bool", []byte{1, 7}, 0},
		{"float64", []byte{0x68, 0, 0, 0, 0, 0, 0, 0, 0}, 0},
		{"one-byte pointer", []byte{0x20, 0xff}, 0},
		{"two-byte pointer", []byte{0x28, 0xff, 0xff}, 0},
		{"three-byte pointer", []byte{0x30, 0xff, 0xff, 0xff}, 0},
		{"four-byte pointer", []byte{0x3f, 0xff, 0xff, 0xff, 0xff}, 0},
		{"map", []byte{0xe1, 0x41, 'k', 0xa0}, 2},
		{"slice", []byte{1, 4, 0xa0}, 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			// Pointer targets are deliberately invalid: skipping must never
			// follow them or charge their payloads.
			base := NewWithoutStringCache(tt.data)
			d := newBudgetedDecoder(&base)
			before := d.budgetRemaining
			next, err := d.nextValueOffsetBudgetedSlow(0, 1)
			require.NoError(t, err)
			require.Equal(t, uint(len(tt.data)), next)
			require.Equal(t, before-tt.children, d.budgetRemaining)
			require.Equal(t, uint32(decodePayloadBudgetBytes), d.payloadRemaining)
			for end := range len(tt.data) {
				base := NewWithoutStringCache(tt.data[:end])
				d := newBudgetedDecoder(&base)
				_, err := d.nextValueOffsetBudgetedSlow(0, 1)
				require.Error(t, err, "truncated at %d", end)
			}
		})
	}
	for _, data := range [][]byte{
		{0, 5}, {0, 6}, {0, 9}, // Container, end marker, and invalid kind.
		{1, 0, 0x41, 'k', 0xa0}, // Extended type 0 is not a map.
	} {
		base := NewWithoutStringCache(data)
		d := newBudgetedDecoder(&base)
		_, err := d.nextValueOffsetBudgetedSlow(0, 1)
		require.Error(t, err)
	}
}

// A skip does not check the size of a scalar against its kind. This is the
// same when the scalar is the skipped value and when it is inside a skipped
// array or map, in reflection and in the skip that generated decoders use.
func TestSkippedScalarSizeAtEveryDepth(t *testing.T) {
	for _, scalar := range []struct {
		name string
		data []byte
	}{
		{"uint16 size 3", []byte{0xa3, 0xff, 0xff, 0xff}},
		{"uint32 size 5", []byte{0xc5, 0, 0, 0, 0, 0}},
		{"float64 size 3", []byte{0x63, 0xff, 0xff, 0xff}},
		{"bool size 2", []byte{2, 7}},
		{"float32 size 1", []byte{1, 8, 0}},
		{"int32 size 5", []byte{5, 1, 0, 0, 0, 0, 0}},
		{"uint64 size 9", append([]byte{9, 2}, make([]byte, 9)...)},
		{"uint128 size 17", append([]byte{17, 3}, make([]byte, 17)...)},
	} {
		for _, depth := range []struct {
			name   string
			header []byte
		}{
			{"skipped value", nil},
			{"in skipped array", []byte{1, 4}},
			{"in skipped map", []byte{0xe1, 0x41, 'a'}},
		} {
			// The record is {"zz": V}. No destination has a zz field.
			data := append([]byte{0xe1, 0x42, 'z', 'z'}, depth.header...)
			data = append(data, scalar.data...)
			t.Run(scalar.name+"/"+depth.name+"/reflection", func(t *testing.T) {
				var result struct {
					A string `maxminddb:"a"`
				}
				d := New(data)
				require.NoError(t, d.Decode(0, &result))
			})
			t.Run(scalar.name+"/"+depth.name+"/any", func(t *testing.T) {
				// A decoded value still gets the size check.
				var result any
				d := New(data)
				require.Error(t, d.Decode(0, &result))
			})
			t.Run(scalar.name+"/"+depth.name+"/uintptr", func(t *testing.T) {
				var result struct {
					Offset uintptr `maxminddb:"zz"`
				}
				d := New(data)
				require.NoError(t, d.Decode(0, &result))
				require.Equal(t, uintptr(4), result.Offset)
			})
			// The record is {"zz": V, "b": "x"}. A wrong skip length breaks b.
			record := append([]byte{0xe2}, data[1:]...)
			record = append(record, 0x41, 'b', 0x41, 'x')
			t.Run(scalar.name+"/"+depth.name+"/path", func(t *testing.T) {
				var result string
				d := New(record)
				require.NoError(t, d.DecodePath(0, []any{"b"}, &result))
				require.Equal(t, "x", result)
			})
			t.Run(scalar.name+"/"+depth.name+"/cursor", func(t *testing.T) {
				entries, err := NewDecoder(NewDataDecoder(record), 0).Cursor().Map()
				require.NoError(t, err)
				_, value, ok := entries.Next(Cursor{})
				require.True(t, ok)
				next, err := value.Skip()
				require.NoError(t, err)
				key, value, ok := entries.Next(next)
				require.True(t, ok)
				require.Equal(t, "b", string(key))
				result, _, err := value.ReadString()
				require.NoError(t, err)
				require.Equal(t, "x", result)
			})
		}
	}
}
