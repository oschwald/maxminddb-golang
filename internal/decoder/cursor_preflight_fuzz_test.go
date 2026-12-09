package decoder

import (
	"errors"
	"slices"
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
	f.Add(append(slices.Clone(pointers), uint16Array(40)...))
	// The same with a target of 32 values. The array passes its preflight,
	// so the walk reaches the checks for a validated container.
	f.Add(append(slices.Clone(pointers), uint16Array(32)...))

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
// the preflight of an enclosing large container succeeded. Every cursor call
// on a value inside such a container must then succeed.
func (w *preflightWalker) walk(c Cursor, validated bool) (Cursor, error) {
	next, err := w.walkValue(c, validated)
	if err != nil && validated && !errors.Is(err, errPreflightWalkBudget) {
		w.t.Fatalf("value at %d failed inside a validated container: %v", c.offset, err)
	}
	return next, err
}

func (w *preflightWalker) walkValue(c Cursor, validated bool) (Cursor, error) {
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
			return Cursor{}, err
		}
		validated = validated || size >= containerPreflightValueCount
		var next Cursor
		for {
			_, value, ok := values.Next(next)
			if !ok {
				return w.end(c, validated, values.End)
			}
			if next, err = w.walk(value, validated); err != nil {
				return Cursor{}, err
			}
		}
	case KindMap:
		entries, err := c.Map()
		if err != nil {
			return Cursor{}, err
		}
		validated = validated || entries.Size()*2 >= containerPreflightValueCount
		var next Cursor
		for {
			_, value, ok := entries.Next(next)
			if !ok {
				return w.end(c, validated, entries.End)
			}
			if next, err = w.walk(value, validated); err != nil {
				return Cursor{}, err
			}
		}
	default:
		return c.Skip()
	}
}

// end returns the successor of the container at c. validated is true when
// the preflight of that container or of an enclosing one succeeded.
func (w *preflightWalker) end(
	c Cursor,
	validated bool,
	end func() (Cursor, error),
) (Cursor, error) {
	next, err := end()
	if err != nil && validated {
		w.t.Fatalf("container at %d has no end after its preflight: %v", c.offset, err)
	}
	return next, err
}
