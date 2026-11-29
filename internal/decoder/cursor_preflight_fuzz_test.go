package decoder

import (
	"errors"
	"testing"
)

// FuzzCursorPreflight reads fuzzed data with a recursive cursor reader that
// runs the size preflight on each container. After the preflight of a large
// container succeeds, the preflight of a container inside it must not fail.
func FuzzCursorPreflight(f *testing.F) {
	f.Add(cursorContainerOf(KindMap, 600, uint16Array(60)))
	f.Add(cursorContainerOf(KindSlice, 1024, uint16Array(2)))
	// Three large arrays nested in each other.
	nested := uint16Array(containerPreflightValueCount)
	for range 2 {
		nested = append(sliceHeader(containerPreflightValueCount), nested...)
		nested = append(nested, uint16Array(containerPreflightValueCount - 1)[4:]...)
	}
	f.Add(nested)
	// A large array of 3-byte pointers to one small array that follows it.
	pointers := cursorContainerOf(KindSlice, 1024, []byte{0x28, 0x04, 0x04})
	f.Add(append(pointers, uint16Array(40)...))

	f.Fuzz(func(t *testing.T, data []byte) {
		w := preflightWalker{t: t, budget: 100_000}
		// The walker reports each property violation itself. Other errors
		// are expected for fuzzed data.
		_, _ = w.walk(
			NewDecoder(NewDataDecoder(data), 0).Cursor(),
			false,
		)
	})
}

var errPreflightWalkBudget = errors.New("walk budget used up")

type preflightWalker struct {
	t      *testing.T
	budget int
}

// walk reads the value at c and returns its successor. validated is true when
// the preflight of an enclosing large container succeeded.
func (w *preflightWalker) walk(c Cursor, validated bool) (Cursor, error) {
	w.budget--
	if w.budget <= 0 {
		return Cursor{}, errPreflightWalkBudget
	}
	kind, err := c.Kind()
	if err != nil {
		return Cursor{}, err
	}
	switch kind {
	case KindSlice:
		values, err := c.Slice()
		if err != nil {
			return Cursor{}, err
		}
		size, err := values.Size()
		if err != nil {
			if validated {
				w.t.Fatalf("slice at %d failed inside a validated container: %v", c.offset, err)
			}
			return Cursor{}, err
		}
		validated = validated || size >= containerPreflightValueCount
		var next Cursor
		for {
			_, value, ok := values.Next(next)
			if !ok {
				return values.End()
			}
			if next, err = w.walk(value, validated); err != nil {
				return Cursor{}, err
			}
		}
	case KindMap:
		entries, err := c.Map()
		if err != nil {
			if validated {
				w.t.Fatalf("map at %d failed inside a validated container: %v", c.offset, err)
			}
			return Cursor{}, err
		}
		validated = validated || entries.Size()*2 >= containerPreflightValueCount
		var next Cursor
		for {
			_, value, ok := entries.Next(next)
			if !ok {
				return entries.End()
			}
			if next, err = w.walk(value, validated); err != nil {
				return Cursor{}, err
			}
		}
	default:
		return c.Skip()
	}
}
