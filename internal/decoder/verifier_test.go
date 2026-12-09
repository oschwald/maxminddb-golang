package decoder

import (
	"bytes"
	"fmt"
	"math/rand/v2"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestVerifyDataSectionRejectsInvalidUTF8(t *testing.T) {
	tests := []struct {
		name string
		data []byte
	}{
		{name: "string", data: []byte{0x42, 0xff, 0xff}},
		{name: "map key", data: []byte{0xe1, 0x41, 0xff, 0xe0}},
		{name: "array element", data: []byte{0x01, 0x04, 0x42, 0xff, 0xff}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := New(tt.data)
			err := d.VerifyDataSection(map[uint]struct{}{0: {}})
			require.ErrorContains(t, err, "invalid UTF-8")
		})
	}
}

func TestVerifyOverwrittenUTF8(t *testing.T) {
	tests := []struct {
		name  string
		value []byte
		valid bool
	}{
		{name: "valid string", value: []byte{0x42, 0xc3, 0xa9}, valid: true},
		{name: "bytes", value: []byte{0x81, 0xff}, valid: true},
		{name: "invalid string", value: []byte{0x41, 0xff}},
		{name: "invalid nested key", value: []byte{0xe1, 0x41, 0xff, 0xe0}},
		{name: "invalid array element", value: []byte{0x01, 0x04, 0x41, 0xff}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// The second "a" overwrites the first value in a decoded Go map.
			data := append([]byte{0xe2, 0x41, 'a'}, tt.value...)
			data = append(data, 0x41, 'a', 0x41, 'x')
			d := New(data)
			for name, err := range map[string]error{
				"data":           d.VerifyDataSection(map[uint]struct{}{0: {}, 3: {}}),
				"metadata":       VerifyMetadata(data),
				"after metadata": VerifyMetadata(append([]byte{0xe0}, data...)),
			} {
				if tt.valid {
					require.NoError(t, err, name)
				} else {
					require.ErrorContains(t, err, "invalid UTF-8", name)
				}
			}
		})
	}
}

// verifyDataSectionTest is one VerifyDataSection case. An empty err means
// that verification must pass.
type verifyDataSectionTest struct {
	name    string
	data    []byte
	targets []uint
	err     string
}

func runVerifyDataSectionTests(t *testing.T, tests []verifyDataSectionTest) {
	t.Helper()
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			offsets := make(map[uint]struct{}, len(tt.targets))
			for _, target := range tt.targets {
				offsets[target] = struct{}{}
			}
			d := New(tt.data)
			err := d.VerifyDataSection(offsets)
			if tt.err == "" {
				require.NoError(t, err)
				return
			}
			require.ErrorContains(t, err, tt.err)
		})
	}
}

func TestVerifyDataSectionAcceptsNestedTargets(t *testing.T) {
	// {"a":{"b":"c"}}: the outer map is at 0, key "a" at 1, the inner map at
	// 3, key "b" at 4, and "c" at 6.
	record := []byte{0xe1, 0x41, 0x61, 0xe1, 0x41, 0x62, 0x41, 0x63}
	twoRecords := append(append([]byte(nil), record...), record...)
	// {"a": pointer to 5} at 0, with the pointer at 3, then "x" at 5.
	nestedPointer := []byte{0xe1, 0x41, 0x61, 0x20, 0x05, 0x41, 0x78}
	// "x" at 0, then a pointer to 0 at 2. The Perl writer writes a record
	// like this when a record value repeats a nested value.
	topLevelPointer := []byte{0x41, 0x78, 0x20, 0x00}

	middle := func(record, offset int) string {
		return fmt.Sprintf(
			"search tree points into the middle of a field in the data record at %d (offset %d)",
			record,
			offset,
		)
	}

	tests := []verifyDataSectionTest{
		{name: "nested map", data: record, targets: []uint{0, 3}},
		{name: "nested key", data: record, targets: []uint{0, 4}},
		{name: "nested string", data: record, targets: []uint{0, 3, 6}},
		{name: "nested in second record", data: twoRecords, targets: []uint{0, 8, 11}},
		{name: "nested pointer", data: nestedPointer, targets: []uint{0, 3, 5}},
		{name: "top-level pointer", data: topLevelPointer, targets: []uint{0, 2}},
		{name: "key payload", data: record, targets: []uint{0, 2}, err: middle(0, 2)},
		{name: "nested key payload", data: record, targets: []uint{0, 5}, err: middle(0, 5)},
		{name: "pointer payload", data: nestedPointer, targets: []uint{0, 4, 5}, err: middle(0, 4)},
		{
			name:    "payload in second record",
			data:    twoRecords,
			targets: []uint{0, 3, 8, 13},
			err:     middle(8, 13),
		},
		{name: "lowest bad target", data: record, targets: []uint{0, 2, 5}, err: middle(0, 2)},
		{
			name:    "nested in record that is not a target",
			data:    twoRecords,
			targets: []uint{0, 11},
			err:     "found data (map[a:map[b:c]]) at 8 that the search tree does not point to",
		},
		{
			name:    "past end",
			data:    record,
			targets: []uint{0, 8},
			err:     "found 1 pointers (of 2) in the search tree that we did not see in the data section",
		},
	}

	runVerifyDataSectionTests(t, tests)
}

func TestVerifyDataSectionChecksDataPointerTargets(t *testing.T) {
	tests := []verifyDataSectionTest{
		{
			// "x" at 0, then {"a": pointer to 0} at 2.
			name:    "backward to field",
			data:    []byte{0x41, 0x78, 0xe1, 0x41, 0x61, 0x20, 0x00},
			targets: []uint{0, 2},
		},
		{
			// {"a": pointer to 5} at 0, then "x" at 5.
			name:    "forward to field",
			data:    []byte{0xe1, 0x41, 0x61, 0x20, 0x05, 0x41, 0x78},
			targets: []uint{0, 5},
		},
		{
			// "AqAr" at 0, then {"a": pointer to 1} at 5. Offset 1 is in
			// the payload of "AqAr", but it decodes as "q".
			name:    "backward into payload",
			data:    []byte{0x44, 0x41, 0x71, 0x41, 0x72, 0xe1, 0x41, 0x61, 0x20, 0x01},
			targets: []uint{0, 5},
			err:     "data section pointer at offset 8 does not point to the start of a field (offset 1)",
		},
		{
			// {"a": pointer to 6} at 0, then "AqAr" at 5.
			name:    "forward into payload",
			data:    []byte{0xe1, 0x41, 0x61, 0x20, 0x06, 0x44, 0x41, 0x71, 0x41, 0x72},
			targets: []uint{0, 5},
			err:     "data section pointer at offset 3 does not point to the start of a field (offset 6)",
		},
	}

	runVerifyDataSectionTests(t, tests)
}

// TestDataVerifierMatchesReflectionDecoder checks that dataVerifier accepts a
// record exactly when the reflection decoder decodes the record into an any.
func TestDataVerifierMatchesReflectionDecoder(t *testing.T) {
	//nolint:gosec // A fixed seed gives the same data sections on each run.
	r := rand.New(rand.NewPCG(1, 2))
	pointer := func(data []byte, target int) []byte {
		return appendTestPointer(data, uint(target))
	}
	// Values that cost more than maxRepeatedCost, or that use much of a
	// budget.
	large := [][]byte{
		// An array of 17 arrays, each with one empty array.
		append([]byte{0x11, 0x04}, bytes.Repeat([]byte{0x01, 0x04, 0x00, 0x04}, 17)...),
		// A map of 600 entries. The decoder checks a container this large
		// before it decodes it.
		append([]byte{0xfe, 0x01, 0x3b}, bytes.Repeat([]byte{0x41, 'a', 0x00, 0x07}, 600)...),
		// An array of 12000 empty uint16 values.
		append([]byte{0x1e, 0x04, 0x2d, 0xc3}, bytes.Repeat([]byte{0xa0}, 12000)...),
		// A bytes value and a string of 600 KiB.
		append([]byte{0x9f, 0x08, 0x5e, 0xe3}, make([]byte, 600<<10)...),
		append([]byte{0x5f, 0x08, 0x5e, 0xe3}, make([]byte, 600<<10)...),
	}

	var accepted, rejected int
	for range 3000 {
		var data []byte
		var starts []int
		var value func(depth int)
		value = func(depth int) {
			starts = append(starts, len(data))
			target := r.IntN(len(data) + 8)
			if r.IntN(8) != 0 {
				target = starts[r.IntN(len(starts))]
			}
			switch k := r.IntN(16); {
			case k < 5:
				data = pointer(data, target)
			case k < 7 && depth < 6:
				count := r.IntN(5)
				data = append(data, byte(count), 0x04)
				for range count {
					value(depth + 1)
				}
			case k < 9 && depth < 6:
				count := r.IntN(4)
				data = append(data, 0xe0|byte(count))
				for range count {
					if r.IntN(3) == 0 {
						data = pointer(data, target)
					} else {
						data = append(data, 0x41, 'k')
					}
					value(depth + 1)
				}
			case k < 10 && depth < 6:
				// A pointer at a depth near the limit.
				data = append(data, bytes.Repeat([]byte{0x01, 0x04}, 500+r.IntN(14))...)
				data = pointer(data, target)
			case k < 12:
				data = append(data, 0x42, 'a', 'b')
			case k < 13:
				data = append(data, 0xa1, 7)
			case k < 14:
				data = append(data, 0x00, 0x07)
			default:
				data = append(data, byte(r.IntN(256)))
			}
		}
		if r.IntN(4) == 0 {
			for range 1 + r.IntN(2) {
				starts = append(starts, len(data))
				data = append(data, large[r.IntN(len(large))]...)
			}
		}
		for range 1 + r.IntN(12) {
			value(0)
		}

		if requireVerifierMatchesDecoder(t, data) {
			accepted++
		} else {
			rejected++
		}
	}
	// The generator must reach both results.
	require.Greater(t, accepted, 100)
	require.Greater(t, rejected, 100)
}

func TestDataVerifierMatchesReflectionDecoderAtBudgetLimits(t *testing.T) {
	array := func(count int) []byte {
		size := count - 285
		value := bytes.Repeat([]byte{0xa0}, 4+count)
		copy(value, []byte{0x1e, 0x04, byte(size >> 8), byte(size)})
		return value
	}
	limit := decodeExpansionBudgetBytes >> decodeBudgetUnitShift

	// A record can hold limit children.
	require.True(t, requireVerifierMatchesDecoder(t, array(limit)))
	require.False(t, requireVerifierMatchesDecoder(t, array(limit+1)))

	// The same limit applies to the recorded cost of a pointer target. The
	// array is at 0. A pointer to it follows, then an array of two pointers.
	shared := append(array(limit/2-1), 0x20, 0x00)
	exact := append(append([]byte(nil), shared...), 0x02, 0x04, 0x20, 0x00, 0x20, 0x00)
	require.True(t, requireVerifierMatchesDecoder(t, exact))
	// One more empty array in the last record.
	over := append(append([]byte(nil), shared...), 0x03, 0x04, 0x20, 0x00, 0x20, 0x00, 0x00, 0x04)
	require.False(t, requireVerifierMatchesDecoder(t, over))
}

// requireVerifierMatchesDecoder checks each record in data with a
// dataVerifier and with the reflection decoder. The two results must be the
// same. It returns true if they accept every record.
func requireVerifierMatchesDecoder(t *testing.T, data []byte) bool {
	t.Helper()
	d := New(data)
	verifier := dataVerifier{decoder: &d, targets: map[uint32]verifiedTarget{}}
	for offset := uint(0); offset < uint(len(data)); {
		var decoded any
		bounded := newBudgetedDecoder(&d)
		want, wantErr := bounded.decodeValue(
			offset,
			addressableValue{Value: reflect.ValueOf(&decoded).Elem()},
			0,
		)
		got, gotErr := verifier.record(offset)
		if wantErr != nil {
			require.Error(t, gotErr, "offset %d: %v", offset, wantErr)
			return false
		}
		require.NoError(t, gotErr, "offset %d", offset)
		require.Equal(t, want, got, "offset %d", offset)
		offset = got
	}
	return true
}

// appendTestPointer appends the shortest pointer to target.
func appendTestPointer(data []byte, target uint) []byte {
	switch {
	case target < pointerBase2:
		return append(data, 0x20|byte(target>>8), byte(target))
	case target < pointerBase3:
		target -= pointerBase2
		return append(data, 0x28|byte(target>>16), byte(target>>8), byte(target))
	case target < pointerBase4:
		target -= pointerBase3
		return append(
			data,
			0x30|byte(target>>24),
			byte(target>>16),
			byte(target>>8),
			byte(target),
		)
	default:
		return append(
			data,
			0x38,
			byte(target>>24),
			byte(target>>16),
			byte(target>>8),
			byte(target),
		)
	}
}

// pointerBase4 is the first target that needs four address bytes.
const pointerBase4 = pointerBase3 + 1<<27

func TestAppendTestPointer(t *testing.T) {
	// Each target, and the length of the shortest pointer to it.
	for target, length := range map[uint]int{
		0:                2,
		pointerBase2 - 1: 2,
		pointerBase2:     3,
		pointerBase3 - 1: 3,
		pointerBase3:     4,
		614404:           4,
		pointerBase4 - 1: 4,
		pointerBase4:     5,
		1<<32 - 1:        5,
	} {
		encoded := appendTestPointer(nil, target)
		require.Len(t, encoded, length, "target %d", target)
		d := NewDataDecoder(encoded)
		kind, size, offset, err := d.decodeCtrlData(0)
		require.NoError(t, err)
		require.Equal(t, KindPointer, kind)
		got, next, err := d.decodePointer(size, offset)
		require.NoError(t, err)
		require.Equal(t, target, got)
		require.Equal(t, uint(len(encoded)), next)
	}
}

func TestDataVerifierMatchesReflectionDecoderForScalars(t *testing.T) {
	for name, data := range map[string][]byte{
		"bool":           {0x01, 0x07},
		"bool size 2":    {0x02, 0x07},
		"float32":        {0x04, 0x08, 0, 0, 0, 0},
		"float32 size 3": {0x03, 0x08, 0, 0, 0},
		"float32 size 5": {0x05, 0x08, 0, 0, 0, 0, 0},
		"float64":        {0x68, 0, 0, 0, 0, 0, 0, 0, 0},
		"float64 size 7": {0x67, 0, 0, 0, 0, 0, 0, 0},
		"uint16":         {0xa2, 0, 0},
		"uint16 size 3":  {0xa3, 0, 0, 0},
		"uint32":         {0xc4, 0, 0, 0, 0},
		"uint32 size 5":  {0xc5, 0, 0, 0, 0, 0},
		"int32":          {0x04, 0x01, 0, 0, 0, 0},
		"int32 size 5":   {0x05, 0x01, 0, 0, 0, 0, 0},
		"uint64":         {0x08, 0x02, 0, 0, 0, 0, 0, 0, 0, 0},
		"uint64 size 9":  {0x09, 0x02, 0, 0, 0, 0, 0, 0, 0, 0, 0},
		"uint128":        append([]byte{0x10, 0x03}, make([]byte, 16)...),
		"uint128 size 17": append(
			[]byte{0x11, 0x03},
			make([]byte, 17)...,
		),
		"unknown kind":         {0x00, 0x09},
		"extended kind 0":      {0x01, 0x00, 0x41, 'k', 0xa0},
		"truncated string":     {0x45, 'a'},
		"truncated bytes":      {0x85, 0x00},
		"map key not a string": {0xe1, 0xa0, 0xa0},
	} {
		t.Run(name, func(t *testing.T) {
			want := !strings.Contains(name, " ")
			require.Equal(t, want, requireVerifierMatchesDecoder(t, data))
			// The same value in an array and as a map value.
			array := append([]byte{0x01, 0x04}, data...)
			require.Equal(t, want, requireVerifierMatchesDecoder(t, array))
			entry := append([]byte{0xe1, 0x41, 'k'}, data...)
			require.Equal(t, want, requireVerifierMatchesDecoder(t, entry))
		})
	}
}

func TestDataVerifierMatchesReflectionDecoderForCycles(t *testing.T) {
	// Each shared value costs more than maxRepeatedCost, so the verifier
	// would record it if the walk passed.
	empty := bytes.Repeat([]byte{0x00, 0x04}, 16)
	for name, data := range map[string][]byte{
		// An array of 17 at 0. Its first value is a pointer to 0.
		"array points to itself": append([]byte{0x11, 0x04, 0x20, 0x00}, empty...),
		// An array at 0 with a pointer to the array at 36, which has a
		// pointer to 0.
		"two arrays": append(
			append([]byte{0x11, 0x04, 0x20, 36}, empty...),
			append([]byte{0x11, 0x04, 0x20, 0x00}, empty...)...,
		),
		// A map at 0. The value of its first key is a pointer to 0.
		"map points to itself": append(
			[]byte{0xe9, 0x41, 'k', 0x20, 0x00},
			bytes.Repeat([]byte{0x41, 'k', 0x00, 0x07}, 8)...,
		),
	} {
		t.Run(name, func(t *testing.T) {
			require.False(t, requireVerifierMatchesDecoder(t, data))
		})
	}
}

// TestDataVerifierMatchesReflectionDecoderAtDepthLimit puts a pointer to a
// recorded target at each depth near the limit. The recorded height of the
// target must give the same limit as the reflection decoder.
func TestDataVerifierMatchesReflectionDecoderAtDepthLimit(t *testing.T) {
	empty := func(count int) []byte { return bytes.Repeat([]byte{0x00, 0x04}, count) }
	// [[[[]]]] costs 3 children, so the verifier does not record it.
	deep := []byte{0x01, 0x04, 0x01, 0x04, 0x01, 0x04, 0x00, 0x04}

	for name, shared := range map[string][]byte{
		// "x" at 0. At 2, an array of 17: a deep value, 15 empty arrays,
		// and a pointer to "x". The walk of the pointer target must not
		// replace the depth of the deep value.
		"deep value before a shallow pointer": slices.Concat(
			[]byte{0x41, 'x'},
			[]byte{0x11, 0x04}, deep, empty(15), []byte{0x20, 0x00},
		),
		// A deep value at 0. At 8, an array of 17: a pointer to the deep
		// value and 16 empty arrays. The walk of the array must keep the
		// depth of the pointer target.
		"pointer to a deep value": slices.Concat(
			deep,
			[]byte{0x11, 0x04, 0x20, 0x00}, empty(16),
		),
		// The same, with the array first. The pointer is a forward pointer.
		"forward pointer to a deep value": slices.Concat(
			[]byte{0x11, 0x04, 0x20, 36}, empty(16),
			deep,
		),
		// An array of 17 at 0 with a pointer to the array of 17 at 36,
		// which holds a deep value. The verifier records both.
		"recorded target in a recorded target": slices.Concat(
			[]byte{0x11, 0x04, 0x20, 36}, empty(16),
			[]byte{0x11, 0x04}, deep, empty(16),
		),
	} {
		t.Run(name, func(t *testing.T) {
			// The array of 17 that the records point to.
			target := uint(bytes.Index(shared, []byte{0x11, 0x04}))
			var accepted, rejected int
			for depth := 495; depth <= 515; depth++ {
				// The shared values, a pointer to the array, then the
				// same pointer in nested arrays.
				data := appendTestPointer(slices.Clone(shared), target)
				data = append(data, bytes.Repeat([]byte{0x01, 0x04}, depth)...)
				data = appendTestPointer(data, target)
				if requireVerifierMatchesDecoder(t, data) {
					accepted++
				} else {
					rejected++
				}
			}
			require.Positive(t, accepted)
			require.Positive(t, rejected)
		})
	}
}

// walkDataSection checks the records in data as VerifyDataSection does, and
// returns the verifier.
func walkDataSection(t *testing.T, data []byte) *dataVerifier {
	t.Helper()
	d := New(data)
	verifier := &dataVerifier{decoder: &d, targets: map[uint32]verifiedTarget{}}
	for offset := uint(0); offset < uint(len(data)); {
		next, err := verifier.record(offset)
		require.NoError(t, err)
		offset = next
	}
	return verifier
}

func TestDataVerifierWalksSharedTargetOnce(t *testing.T) {
	// An array of 16384 empty uint16 values at 0.
	shared := append([]byte{0x1e, 0x04, 0x3e, 0xe3}, bytes.Repeat([]byte{0xa0}, 16384)...)

	walk := walkDataSection

	t.Run("same depth", func(t *testing.T) {
		data := slices.Clone(shared)
		for range 1000 {
			data = append(data, 0x20, 0x00)
		}
		require.Equal(t, uint(1), walk(t, data).walks)
	})

	t.Run("each depth", func(t *testing.T) {
		// Record n holds the pointer in n nested arrays, so each pointer is
		// deeper than the pointer before it. The array has height 1, so
		// the deepest valid pointer is at depth maximumDataStructureDepth-1.
		// Only that pointer needs a second walk.
		data := slices.Clone(shared)
		for depth := range maximumDataStructureDepth - 1 {
			data = append(data, bytes.Repeat([]byte{0x01, 0x04}, depth)...)
			data = append(data, 0x20, 0x00)
		}
		verifier := walk(t, data)
		require.Equal(t, uint(2), verifier.walks)
		require.Equal(
			t,
			uint16(maximumDataStructureDepth-1),
			verifier.targets[0].depth,
			"a record reached the depth limit of the target",
		)
	})

	t.Run("depth limit", func(t *testing.T) {
		// A pointer at depth 0, then many pointers at the deepest valid
		// depth.
		data := append(slices.Clone(shared), 0x20, 0x00)
		for range 100 {
			data = append(
				data,
				bytes.Repeat([]byte{0x01, 0x04}, maximumDataStructureDepth-2)...,
			)
			data = append(data, 0x20, 0x00)
		}
		require.Equal(t, uint(2), walk(t, data).walks)
	})

	t.Run("cost limit", func(t *testing.T) {
		// 16 children cost maxRepeatedCost, so the verifier walks the
		// target for each pointer. It records a target of 17 children.
		for children, walks := range map[int]uint{16: 100, 17: 1} {
			data := append([]byte{byte(children), 0x04}, bytes.Repeat([]byte{0xa0}, children)...)
			for range 100 {
				data = append(data, 0x20, 0x00)
			}
			verifier := walk(t, data)
			require.Equal(t, walks, verifier.walks, "%d children", children)
			require.Len(t, verifier.targets, int(1-walks/100), "%d children", children)
		}
	})
}

func TestVerifyDataSectionDecodesSharedTargetOnce(t *testing.T) {
	const size = 1 << 20
	const records = 256
	extra := size - 65821 // A 31 size field adds 65821 to the 3 size bytes.
	large := func(ctrl, fill byte) []byte {
		value := bytes.Repeat([]byte{fill}, 4+size)
		copy(value, []byte{ctrl, byte(extra >> 16), byte(extra >> 8), byte(extra)})
		return value
	}
	// An array of 16384 empty uint16 values.
	array := append([]byte{0x1e, 0x04, 0x3e, 0xe3}, bytes.Repeat([]byte{0xa0}, 16384)...)

	// Each case has one shared value at offset 0, then many records that
	// point to it.
	tests := []struct {
		name   string
		shared []byte
		record []byte
		walks  uint
	}{
		{name: "top-level pointer", shared: large(0x9f, 0), record: []byte{0x20, 0x00}, walks: 1},
		{
			name:   "pointer in array",
			shared: large(0x9f, 0),
			record: []byte{0x01, 0x04, 0x20, 0x00},
			walks:  1,
		},
		{
			name:   "pointer in map",
			shared: large(0x9f, 0),
			record: []byte{0xe1, 0x41, 'a', 0x20, 0x00},
			walks:  1,
		},
		{
			name:   "pointer as map key",
			shared: large(0x5f, 'a'),
			record: []byte{0xe1, 0x20, 0x00, 0x00, 0x07},
			// The verifier checks a key pointer as a key, with no walk.
			walks: 0,
		},
		{name: "pointer to array", shared: array, record: []byte{0x20, 0x00}, walks: 1},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			data := append([]byte(nil), tt.shared...)
			offsets := map[uint]struct{}{0: {}}
			for range records {
				offsets[uint(len(data))] = struct{}{}
				data = append(data, tt.record...)
			}
			d := New(data)
			var before, after runtime.MemStats
			runtime.ReadMemStats(&before)
			walks, err := d.verifyDataSection(offsets)
			runtime.ReadMemStats(&after)
			require.NoError(t, err)

			// Before the fix, each record walked the shared value again.
			require.Equal(t, tt.walks, walks)
			// The walk count does not show a copy of the value, as for a
			// key that the verifier decodes for each record.
			require.Less(t, after.TotalAlloc-before.TotalAlloc, uint64(8<<20))
		})
	}
}

func TestVerifyDataSectionChargesSharedTargetToEachRecord(t *testing.T) {
	// A bytes value of 1 MiB at 0, then a pointer to it at pointer.
	size := 1 << 20
	extra := size - 65821
	data := make([]byte, 4+size, 4+size+16)
	copy(data, []byte{0x9f, byte(extra >> 16), byte(extra >> 8), byte(extra)})
	pointer := uint(len(data))
	data = append(data, 0x20, 0x00)

	// Two pointers fit in the 2 MiB payload budget of a record.
	two := uint(len(data))
	data = append(data, 0x02, 0x04, 0x20, 0x00, 0x20, 0x00)
	d := New(data)
	require.NoError(t, d.VerifyDataSection(map[uint]struct{}{0: {}, pointer: {}, two: {}}))

	// Three pointers do not, although an earlier record decoded the target.
	three := uint(len(data))
	data = append(data, 0x03, 0x04, 0x20, 0x00, 0x20, 0x00, 0x20, 0x00)
	d = New(data)
	require.ErrorContains(
		t,
		d.VerifyDataSection(map[uint]struct{}{0: {}, pointer: {}, two: {}, three: {}}),
		"exceeded maximum decoded record size",
	)

	// An array of 16384 empty uint16 values at 0, then a pointer to it.
	data = append([]byte{0x1e, 0x04, 0x3e, 0xe3}, bytes.Repeat([]byte{0xa0}, 16384)...)
	pointer = uint(len(data))
	data = append(data, 0x20, 0x00)

	// One pointer fits in the container budget of a record. The budget
	// holds 32768 values, and the record uses 1 + 16384.
	one := uint(len(data))
	data = append(data, 0x01, 0x04, 0x20, 0x00)
	d = New(data)
	require.NoError(t, d.VerifyDataSection(map[uint]struct{}{0: {}, pointer: {}, one: {}}))

	// Two pointers do not.
	two = uint(len(data))
	data = append(data, 0x02, 0x04, 0x20, 0x00, 0x20, 0x00)
	d = New(data)
	require.ErrorContains(
		t,
		d.VerifyDataSection(map[uint]struct{}{0: {}, pointer: {}, one: {}, two: {}}),
		"exceeded maximum decoded record size",
	)
}

func TestVerifyDataSectionChargesSharedKeyToEachRecord(t *testing.T) {
	// A string of 4 KiB at 0, then a map whose keys are pointers to it. The
	// verifier does not copy these keys, but it must charge them.
	const keySize = 4 << 10
	exactCount := decodePayloadBudgetBytes / keySize

	data, root := pointer4KKeyMap(exactCount)
	d := New(data)
	require.NoError(t, d.VerifyDataSection(map[uint]struct{}{0: {}, root: {}}))

	data, root = pointer4KKeyMap(exactCount + 1)
	d = New(data)
	require.ErrorContains(
		t,
		d.VerifyDataSection(map[uint]struct{}{0: {}, root: {}}),
		"exceeded maximum decoded record size",
	)
}

func TestVerifyDataSectionChecksDepthOfSharedTarget(t *testing.T) {
	// Each shared value costs more than maxRepeatedCost.
	// An array of 17 arrays, each with one empty array.
	arrays := append([]byte{0x11, 0x04}, bytes.Repeat([]byte{0x01, 0x04, 0x00, 0x04}, 17)...)
	// A map of 600 entries, {"a": false}. The key of the last entry is a
	// pointer to the first key, at 3. The decoder checks a container this
	// large before it decodes it.
	largeMap := bytes.Repeat([]byte{0x41, 'a', 0x00, 0x07}, 600)
	largeMap = append([]byte{0xfe, 0x01, 0x3b}, largeMap[:len(largeMap)-4]...)
	largeMap = append(largeMap, 0x20, 0x03, 0x00, 0x07)

	for name, shared := range map[string][]byte{"arrays": arrays, "large map": largeMap} {
		t.Run(name, func(t *testing.T) {
			// The shared value at 0, then an optional pointer to it, then
			// the pointer in nested arrays.
			verify := func(depth int, topLevelPointer bool) error {
				data := append([]byte(nil), shared...)
				offsets := map[uint]struct{}{0: {}}
				if topLevelPointer {
					offsets[uint(len(data))] = struct{}{}
					data = append(data, 0x20, 0x00)
				}
				offsets[uint(len(data))] = struct{}{}
				data = append(data, bytes.Repeat([]byte{0x01, 0x04}, depth)...)
				data = append(data, 0x20, 0x00)
				requireVerifierMatchesDecoder(t, data)
				d := New(data)
				return d.VerifyDataSection(offsets)
			}

			// Find the deepest record that passes without an earlier
			// pointer.
			limit := 0
			for depth := 500; depth <= 520; depth++ {
				if verify(depth, false) != nil {
					break
				}
				limit = depth
			}
			require.NotZero(t, limit)

			// An earlier pointer at depth 0 must not change the result.
			require.NoError(t, verify(limit-1, true))
			require.NoError(t, verify(limit, true))
			require.ErrorContains(
				t,
				verify(limit+1, true),
				"exceeded maximum data structure depth",
			)
		})
	}
}

func TestVerifyDataSectionChecksDepthOfNestedSharedTarget(t *testing.T) {
	// The inner value is an array of 17 arrays, each with one empty array.
	// The outer value is an array of a pointer to the inner value and 16
	// empty arrays. Each value costs more than maxRepeatedCost.
	inner := append([]byte{0x11, 0x04}, bytes.Repeat([]byte{0x01, 0x04, 0x00, 0x04}, 17)...)
	outer := append([]byte{0x11, 0x04, 0x20, 0x00}, bytes.Repeat([]byte{0x00, 0x04}, 16)...)

	// The values, then a pointer to the last value, then the same pointer in
	// nested arrays.
	verify := func(depth int, values ...[]byte) error {
		var data []byte
		var last uint
		offsets := map[uint]struct{}{}
		for _, value := range values {
			last = uint(len(data))
			offsets[last] = struct{}{}
			data = append(data, value...)
		}
		pointer := []byte{0x20, byte(last)}
		offsets[uint(len(data))] = struct{}{}
		data = append(data, pointer...)
		offsets[uint(len(data))] = struct{}{}
		data = append(data, bytes.Repeat([]byte{0x01, 0x04}, depth)...)
		data = append(data, pointer...)
		requireVerifierMatchesDecoder(t, data)
		d := New(data)
		return d.VerifyDataSection(offsets)
	}

	// Find the deepest record that can point to the inner value.
	limit := 0
	for depth := 500; depth <= 520; depth++ {
		if verify(depth, inner) != nil {
			break
		}
		limit = depth
	}
	require.NotZero(t, limit)

	// The outer array and its pointer put the inner value two levels deeper.
	// The verifier decodes the outer value after it recorded the inner value.
	require.NoError(t, verify(limit-2, inner, outer))
	require.ErrorContains(
		t,
		verify(limit-1, inner, outer),
		"exceeded maximum data structure depth",
	)
}

func TestVerifyDataSectionDecodesSharedTargetOnceAtEachDepth(t *testing.T) {
	// A bytes value of 1 MiB at 0. Record n holds a pointer to it in n
	// nested arrays, so each pointer is deeper than the pointer before it.
	size := 1 << 20
	extra := size - 65821
	data := make([]byte, 4+size, 4+size+300*300)
	copy(data, []byte{0x9f, byte(extra >> 16), byte(extra >> 8), byte(extra)})
	offsets := map[uint]struct{}{0: {}}
	for depth := range 256 {
		offsets[uint(len(data))] = struct{}{}
		data = append(data, bytes.Repeat([]byte{0x01, 0x04}, depth)...)
		data = append(data, 0x20, 0x00)
	}
	d := New(data)
	walks, err := d.verifyDataSection(offsets)
	require.NoError(t, err)
	require.Equal(t, uint(1), walks)
}

func TestVerifyDataSectionShowsValueOfUnreferencedPointer(t *testing.T) {
	// An array of 17 uint16 values at 0. It costs more than maxRepeatedCost.
	// Then a pointer to it, and a second pointer that is not a target.
	data := append([]byte{0x11, 0x04}, bytes.Repeat([]byte{0xa1, 0x01}, 17)...)
	pointer := uint(len(data))
	data = append(data, 0x20, 0x00, 0x20, 0x00)
	d := New(data)
	require.EqualError(
		t,
		d.VerifyDataSection(map[uint]struct{}{0: {}, pointer: {}}),
		fmt.Sprintf(
			"found data ([1%s]) at %d that the search tree does not point to",
			strings.Repeat(" 1", 16),
			pointer+2,
		),
	)
}

func TestVerifyMetadataChecksPointerTargets(t *testing.T) {
	pointerErr := func(offset, target int) string {
		return fmt.Sprintf(
			"metadata pointer at offset %d does not point to the start of a field (offset %d)",
			offset,
			target,
		)
	}
	// In each case, "AqAr" is a string whose payload offset decodes as "q".
	tests := []struct {
		name     string
		metadata []byte
		err      string
	}{
		{
			// {"a": "AqAr", "b": pointer to 3}, with the pointer at 10.
			name:     "backward to field",
			metadata: []byte{0xe2, 0x41, 'a', 0x44, 'A', 'q', 'A', 'r', 0x41, 'b', 0x20, 3},
		},
		{
			name:     "backward into payload",
			metadata: []byte{0xe2, 0x41, 'a', 0x44, 'A', 'q', 'A', 'r', 0x41, 'b', 0x20, 4},
			err:      pointerErr(10, 4),
		},
		{
			// {"a": pointer to 7, "b": "AqAr"}, with the pointer at 3.
			name:     "forward to field",
			metadata: []byte{0xe2, 0x41, 'a', 0x20, 7, 0x41, 'b', 0x44, 'A', 'q', 'A', 'r'},
		},
		{
			name:     "forward into payload",
			metadata: []byte{0xe2, 0x41, 'a', 0x20, 8, 0x41, 'b', 0x44, 'A', 'q', 'A', 'r'},
			err:      pointerErr(3, 8),
		},
		{
			// {"a": pointer to 5}, then "AqAr" at 5 after the map.
			name:     "after map to field",
			metadata: []byte{0xe1, 0x41, 'a', 0x20, 5, 0x44, 'A', 'q', 'A', 'r'},
		},
		{
			name:     "after map into payload",
			metadata: []byte{0xe1, 0x41, 'a', 0x20, 6, 0x44, 'A', 'q', 'A', 'r'},
			err:      pointerErr(3, 6),
		},
		{
			// {"a": "AqAr", "b": pointer to 12}, then {"c": pointer to 4} at 12.
			// The pointer at 15, after the map, points into the map.
			name: "from after map into payload",
			metadata: []byte{
				0xe2, 0x41, 'a', 0x44, 'A', 'q', 'A', 'r', 0x41, 'b', 0x20, 12,
				0xe1, 0x41, 'c', 0x20, 4,
			},
			err: pointerErr(15, 4),
		},
		{
			// {"a": "x"}, then "y", which no pointer reaches.
			name:     "unreferenced value after map",
			metadata: []byte{0xe1, 0x41, 'a', 0x41, 'x', 0x41, 'y'},
		},
		{
			// {"a": "x"}, then a string header with no payload.
			name:     "invalid value after map",
			metadata: []byte{0xe1, 0x41, 'a', 0x41, 'x', 0x42},
			err:      "invalid value after the metadata map (unexpected end of database) at offset of 5",
		},
		{
			name:     "invalid UTF-8 after map",
			metadata: []byte{0xe1, 0x41, 'a', 0x41, 'x', 0x41, 0xff},
			err:      "invalid UTF-8 string at offset 5",
		},
		{
			name:     "pointer to pointer after map",
			metadata: []byte{0xe1, 0x41, 'a', 0x41, 'x', 0x20, 7, 0x20, 3},
			err:      "invalid pointer to pointer at offset 7",
		},
		{
			name:     "map key that is not a string after map",
			metadata: []byte{0xe1, 0x41, 'a', 0x41, 'x', 0xe1, 0xa1, 5, 0x41, 'y'},
			err:      "unexpected map key type: Uint16",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := VerifyMetadata(tt.metadata)
			if tt.err == "" {
				require.NoError(t, err)
				return
			}
			require.ErrorContains(t, err, tt.err)
		})
	}
}

func TestVerifyMetadataKeys(t *testing.T) {
	encodeString := func(s string) []byte {
		return append([]byte{0x40 | byte(len(s))}, s...)
	}
	// The test has its own list from the MaxMind DB specification, so that a
	// key removed from requiredMetadataKinds fails its case.
	requiredKinds := []struct {
		key  string
		kind Kind
	}{
		{"binary_format_major_version", KindUint16},
		{"binary_format_minor_version", KindUint16},
		{"build_epoch", KindUint64},
		{"database_type", KindString},
		{"ip_version", KindUint16},
		{"node_count", KindUint32},
		{"record_size", KindUint16},
	}
	values := map[Kind][]byte{
		KindUint16: {0xa1, 1},
		KindUint32: {0xc1, 1},
		KindUint64: {0x01, 0x02, 1},
		KindString: encodeString("x"),
	}
	// encodeMap returns the metadata map without the key skip. It stores
	// replacement, if not nil, as the value of the key replace.
	encodeMap := func(skip, replace string, replacement []byte) []byte {
		metadata := []byte{0xe0}
		for _, required := range requiredKinds {
			if required.key == skip {
				continue
			}
			metadata[0]++
			metadata = append(metadata, encodeString(required.key)...)
			if required.key == replace {
				metadata = append(metadata, replacement...)
			} else {
				metadata = append(metadata, values[required.kind]...)
			}
		}
		return metadata
	}

	valid := encodeMap("", "", nil)
	require.NoError(t, VerifyMetadataKeys(valid))
	// A pointer to the map, then the map.
	require.NoError(t, VerifyMetadataKeys(append([]byte{0x20, 2}, valid...)))
	require.EqualError(
		t,
		VerifyMetadataKeys(encodeString("x")),
		"metadata - Expected: Map Actual: String",
	)

	for _, required := range requiredKinds {
		t.Run(required.key, func(t *testing.T) {
			require.EqualError(
				t,
				VerifyMetadataKeys(encodeMap(required.key, "", nil)),
				"metadata does not have the required key "+required.key,
			)
			// 0x00 0x07 is the boolean false.
			require.EqualError(
				t,
				VerifyMetadataKeys(encodeMap("", required.key, []byte{0x00, 0x07})),
				fmt.Sprintf(
					"metadata key %s - Expected: %v Actual: Bool",
					required.key,
					required.kind,
				),
			)
		})
	}
}

func TestVerifyMetadataSharesOneBudget(t *testing.T) {
	// {"a": "x"}, then a string of almost 1 MiB at 5, then pointers to it.
	// The map, the string, and one pointer fit in the 2 MiB payload budget of
	// the section, so a second pointer must fail. Pointers cannot multiply
	// the work.
	size := 1<<20 - 16
	extra := size - 65821 // A 31 size field adds 65821 to the 3 size bytes.
	header := []byte{
		0xe1,
		0x41,
		'a',
		0x41,
		'x',
		0x5f,
		byte(extra >> 16),
		byte(extra >> 8),
		byte(extra),
	}
	metadata := make([]byte, len(header)+size, len(header)+size+4)
	copy(metadata, header)

	metadata = append(metadata, 0x20, 5)
	require.NoError(t, VerifyMetadata(metadata))

	metadata = append(metadata, 0x20, 5)
	require.ErrorContains(t, VerifyMetadata(metadata), "exceeded maximum decoded record size")
}

func TestVerifyNestedErrorHasOneOffset(t *testing.T) {
	// "x", then map{"a": [a string that claims 5 bytes, with 1 present]}.
	record := []byte{0xe1, 0x41, 'a', 0x01, 0x04, 0x45, 'a'}
	data := append([]byte{0x41, 'x'}, record...)
	d := New(data)
	require.EqualError(
		t,
		d.VerifyDataSection(map[uint]struct{}{0: {}, 2: {}}),
		"received decoding error (path /a/0: unexpected end of database) at offset of 2",
	)

	// An empty metadata map, then the same value at offset 1.
	require.EqualError(
		t,
		VerifyMetadata(append([]byte{0xe0}, record...)),
		"invalid value after the metadata map "+
			"(path /a/0: unexpected end of database) at offset of 1",
	)
}

func TestVerifyDataSectionShortensUnreferencedValue(t *testing.T) {
	// A string of 1,025 bytes at 0 that is not a target.
	data := append([]byte{0x5e, 0x02, 0xe4}, bytes.Repeat([]byte{'a'}, 1025)...)
	d := New(data)
	require.EqualError(
		t,
		d.VerifyDataSection(map[uint]struct{}{}),
		"found data ("+strings.Repeat("a", 64)+"...(1025 bytes)) at 0 that the search tree "+
			"does not point to",
	)

	// Bytes of 512 zeros. The limit is for the text of the value, which is
	// 1,025 bytes long, and not for its 512 bytes.
	data = append([]byte{0x9e, 0x00, 0xe3}, make([]byte, 512)...)
	d = New(data)
	require.EqualError(
		t,
		d.VerifyDataSection(map[uint]struct{}{}),
		"found data ("+("[" + strings.Repeat("0 ", 32))[:64]+"...(1025 bytes)) at 0 that the "+
			"search tree does not point to",
	)
}
