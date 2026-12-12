package decoder

import (
	"errors"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Inner type with UnmarshalMaxMindDB.
type testInnerNested struct {
	Value  string
	custom bool // track if custom unmarshaler was called
}

func (i *testInnerNested) UnmarshalMaxMindDB(d *Decoder) error {
	i.custom = true
	str, err := d.ReadString()
	if err != nil {
		return err
	}
	i.Value = "custom:" + str
	return nil
}

func TestAnonymousStructPromotedUnmarshaler(t *testing.T) {
	type anon = struct{ testInnerNested }
	want := anon{testInnerNested{Value: "custom:x", custom: true}}
	mapData := []byte{0xe1, 0x41, 'f', 0x41, 'x'}
	decode := func(data []byte, v any) error {
		d := New(data)
		return d.Decode(0, v)
	}

	t.Run("root", func(t *testing.T) {
		var result anon
		require.NoError(t, decode([]byte{0x41, 'x'}, &result))
		require.Equal(t, want, result)
	})

	t.Run("field", func(t *testing.T) {
		var result struct {
			F anon `maxminddb:"f"`
		}
		require.NoError(t, decode(mapData, &result))
		require.Equal(t, want, result.F)
	})

	t.Run("pointer field", func(t *testing.T) {
		var result struct {
			F *anon `maxminddb:"f"`
		}
		require.NoError(t, decode(mapData, &result))
		require.Equal(t, &want, result.F)
	})

	t.Run("slice element", func(t *testing.T) {
		var result []anon
		data := []byte{0x02, 0x04, 0x41, 'x', 0x41, 'x'}
		require.NoError(t, decode(data, &result))
		require.Equal(t, []anon{want, want}, result)
	})

	t.Run("slice field element", func(t *testing.T) {
		var result struct {
			F []anon `maxminddb:"f"`
		}
		data := []byte{0xe1, 0x41, 'f', 0x01, 0x04, 0x41, 'x'}
		require.NoError(t, decode(data, &result))
		require.Equal(t, []anon{want}, result.F)
	})

	t.Run("map value", func(t *testing.T) {
		var result map[string]anon
		require.NoError(t, decode(mapData, &result))
		require.Equal(t, map[string]anon{"f": want}, result)
	})

	t.Run("DecodePath", func(t *testing.T) {
		var result anon
		d := New(mapData)
		require.NoError(t, d.DecodePath(0, []any{"f"}, &result))
		require.Equal(t, want, result)
	})

	t.Run("cursor callback takes the whole map", func(t *testing.T) {
		var result struct {
			F struct {
				skippingMapKey

				Sibling string `maxminddb:"sibling"`
			} `maxminddb:"f"`
		}
		result.F.Sibling = "keep"
		data := []byte{0xe1, 0x41, 'f', 0xe1, 0x47, 's', 'i', 'b', 'l', 'i', 'n', 'g', 0x41, 'x'}
		require.NoError(t, decode(data, &result))
		require.Equal(t, "keep", result.F.Sibling)
	})

	t.Run("no promoted method", func(t *testing.T) {
		var result struct {
			F struct {
				V string `maxminddb:"v"`
			} `maxminddb:"f"`
		}
		data := []byte{0xe1, 0x41, 'f', 0xe1, 0x41, 'v', 0x41, 'x'}
		require.NoError(t, decode(data, &result))
		require.Equal(t, "x", result.F.V)
	})
}

// TestInnerExported is testInnerNested with an exported name, so an unnamed
// struct that embeds a pointer to it can have the pointer set.
type TestInnerExported struct {
	Value  string
	custom bool
}

func (i *TestInnerExported) UnmarshalMaxMindDB(d *Decoder) error {
	i.custom = true
	str, err := d.ReadString()
	if err != nil {
		return err
	}
	i.Value = "custom:" + str
	return nil
}

func TestAnonymousStructPromotedUnmarshalerNilEmbedded(t *testing.T) {
	stringData := []byte{0xe1, 0x41, 'f', 0x41, 'x'} // {"f": "x"}
	want := &TestInnerExported{Value: "custom:x", custom: true}
	decode := func(data []byte, v any) error {
		d := New(data)
		return d.Decode(0, v)
	}

	t.Run("nil embedded pointer is allocated", func(t *testing.T) {
		var result struct {
			F struct{ *TestInnerExported } `maxminddb:"f"`
		}
		require.NoError(t, decode(stringData, &result))
		require.Equal(t, want, result.F.TestInnerExported)
	})

	t.Run("existing embedded pointer is reused", func(t *testing.T) {
		existing := &TestInnerExported{}
		var result struct {
			F struct{ *TestInnerExported } `maxminddb:"f"`
		}
		result.F.TestInnerExported = existing
		require.NoError(t, decode(stringData, &result))
		require.Same(t, existing, result.F.TestInnerExported)
		require.Equal(t, want, existing)
	})

	t.Run("map value", func(t *testing.T) {
		var result map[string]struct{ *TestInnerExported }
		require.NoError(t, decode(stringData, &result))
		require.Equal(t, want, result["f"].TestInnerExported)
	})

	t.Run("map key", func(t *testing.T) {
		var result map[struct{ *TestInnerExported }]string
		require.NoError(t, decode(stringData, &result))
		require.Len(t, result, 1)
		for key, value := range result {
			require.Equal(
				t,
				&TestInnerExported{Value: "custom:f", custom: true},
				key.TestInnerExported,
			)
			require.Equal(t, "x", value)
		}
	})

	t.Run("allocation is undone on error", func(t *testing.T) {
		var result struct {
			F struct{ *TestInnerExported } `maxminddb:"f"`
		}
		data := []byte{0xe1, 0x41, 'f', 0xe0} // {"f": {}}
		require.Error(t, decode(data, &result))
		require.Nil(t, result.F.TestInnerExported)
	})

	// The decoder cannot set an embedded pointer to an unexported type, so it
	// decodes the struct by its fields, as it did before it called promoted
	// unmarshalers.
	t.Run("nil unexported embedded pointer", func(t *testing.T) {
		var result struct {
			F struct{ *testInnerNested } `maxminddb:"f"`
		}
		data := []byte{0xe1, 0x41, 'f', 0xe0} // {"f": {}}
		require.NoError(t, decode(data, &result))
		require.Nil(t, result.F.testInnerNested)
	})

	t.Run("nil embedded interface", func(t *testing.T) {
		var result struct {
			F struct{ Unmarshaler } `maxminddb:"f"`
		}
		data := []byte{0xe1, 0x41, 'f', 0xe0} // {"f": {}}
		require.NoError(t, decode(data, &result))
		require.Nil(t, result.F.Unmarshaler)
	})

	t.Run("embedded interface with a value", func(t *testing.T) {
		inner := &TestInnerExported{}
		var result struct {
			F struct{ Unmarshaler } `maxminddb:"f"`
		}
		result.F.Unmarshaler = inner
		require.NoError(t, decode(stringData, &result))
		require.Equal(t, want, inner)
	})
}

// TestOuterExported gets its unmarshaler from an embedded pointer.
type TestOuterExported struct{ *TestInnerExported }

// TestWrapperExported gets its unmarshaler from an embedded value.
type TestWrapperExported struct{ TestInnerExported }

// TestDirectExported declares its own unmarshaler.
type TestDirectExported struct{ V string }

func (v *TestDirectExported) UnmarshalMaxMindDB(d *Decoder) error {
	str, err := d.ReadString()
	if err != nil {
		return err
	}
	v.V = "direct:" + str
	return nil
}

// TestShadowingExported declares its own unmarshaler and also embeds a type
// that has one, so the decoder cannot tell which of the two it declares.
type TestShadowingExported struct{ TestWrapperExported }

func (v *TestShadowingExported) UnmarshalMaxMindDB(d *Decoder) error {
	str, err := d.ReadString()
	v.Value = "shadowing:" + str
	return err
}

// TestInterfaceHolderExported gets its unmarshaler from an embedded interface.
type TestInterfaceHolderExported struct{ Unmarshaler }

// TestDeclaringHolderExported declares its own unmarshaler and also embeds an
// interface that has one.
type TestDeclaringHolderExported struct {
	Unmarshaler

	V string
}

func (v *TestDeclaringHolderExported) UnmarshalMaxMindDB(d *Decoder) error {
	str, err := d.ReadString()
	v.V = "declaring:" + str
	return err
}

// TestDeclaringOuterExported declares its own unmarshaler and also embeds a
// pointer to a type that has one. Its method reports whether the pointer was
// nil.
type TestDeclaringOuterExported struct {
	*TestInnerExported

	SawNil bool
}

func (v *TestDeclaringOuterExported) UnmarshalMaxMindDB(d *Decoder) error {
	v.SawNil = v.TestInnerExported == nil
	_, err := d.ReadString()
	return err
}

func TestAnonymousStructPromotedUnmarshalerPromotionPath(t *testing.T) {
	stringData := []byte{0xe1, 0x41, 'f', 0x41, 'x'} // {"f": "x"}
	want := &TestInnerExported{Value: "custom:x", custom: true}
	decode := func(data []byte, v any) error {
		d := New(data)
		return d.Decode(0, v)
	}

	// The decoder does not set a pointer inside a named type, which may
	// declare the method itself, so it decodes the struct by its fields, as
	// before.
	t.Run("nil pointer inside a named embedded struct", func(t *testing.T) {
		var result struct {
			F struct{ TestOuterExported } `maxminddb:"f"`
		}
		require.ErrorContains(t, decode(stringData, &result), "cannot unmarshal")
		require.Nil(t, result.F.TestInnerExported)
	})

	t.Run("pointer inside a named embedded struct that is set", func(t *testing.T) {
		var result struct {
			F struct{ TestOuterExported } `maxminddb:"f"`
		}
		result.F.TestInnerExported = &TestInnerExported{}
		require.NoError(t, decode(stringData, &result))
		require.Equal(t, want, result.F.TestInnerExported)
	})

	t.Run("nil pointers on two levels", func(t *testing.T) {
		var result struct {
			F struct{ *TestOuterExported } `maxminddb:"f"`
		}
		require.ErrorContains(t, decode(stringData, &result), "cannot unmarshal")
		require.Nil(t, result.F.TestOuterExported)
	})

	t.Run("fallback leaves nested pointers nil", func(t *testing.T) {
		var result struct {
			F struct{ *TestOuterExported } `maxminddb:"f"`
		}
		data := []byte{0xe1, 0x41, 'f', 0xe0} // {"f": {}}
		require.NoError(t, decode(data, &result))
		require.Nil(t, result.F.TestOuterExported)
	})

	// Go promotes the method of the shallower field, so the nil pointer to the
	// deeper one does not matter.
	t.Run("shallower method wins over a nil deeper one", func(t *testing.T) {
		var result struct {
			F struct {
				TestDirectExported
				*TestWrapperExported
			} `maxminddb:"f"`
		}
		require.NoError(t, decode(stringData, &result))
		require.Equal(t, "direct:x", result.F.V)
		require.Nil(t, result.F.TestWrapperExported)
	})

	t.Run("nil embedded pointer with a cursor unmarshaler", func(t *testing.T) {
		var result struct {
			F struct{ *TestCursorExported } `maxminddb:"f"`
		}
		require.NoError(t, decode(stringData, &result))
		require.Equal(t, &TestCursorExported{Value: "cursor:x"}, result.F.TestCursorExported)
	})

	t.Run("nil embedded cursor unmarshaler interface", func(t *testing.T) {
		var result struct {
			F struct{ CursorUnmarshaler } `maxminddb:"f"`
		}
		data := []byte{0xe1, 0x41, 'f', 0xe0} // {"f": {}}
		require.NoError(t, decode(data, &result))
		require.Nil(t, result.F.CursorUnmarshaler)
	})

	// Go calls the method of the shadowing type. The decoder cannot be sure
	// of that, so it decodes the struct by its fields instead of calling a
	// method on a nil pointer.
	t.Run("unsure path falls back", func(t *testing.T) {
		var result struct {
			F struct {
				*TestShadowingExported
				TestOuterExported
			} `maxminddb:"f"`
		}
		require.ErrorContains(t, decode(stringData, &result), "cannot unmarshal")
		require.Nil(t, result.F.TestShadowingExported)
		require.Nil(t, result.F.TestInnerExported)
	})

	t.Run("fallback undoes its allocations", func(t *testing.T) {
		var result struct {
			F struct{ *TestInterfaceHolderExported } `maxminddb:"f"`
		}
		data := []byte{0xe1, 0x41, 'f', 0xe0} // {"f": {}}
		require.NoError(t, decode(data, &result))
		require.Nil(t, result.F.TestInterfaceHolderExported)
	})

	// Go takes TestShadowingExported's method at depth 1. The decoder cannot
	// tell which field declares it, but with no nil pointer or interface on
	// any way to it, it calls the method.
	t.Run("unsure path without nil fields", func(t *testing.T) {
		type both = struct {
			TestShadowingExported
			TestWrapperExported
		}
		var result struct {
			F both `maxminddb:"f"`
		}
		require.NoError(t, decode(stringData, &result))
		require.Equal(t, "shadowing:x", result.F.TestShadowingExported.Value)

		var root both
		require.NoError(t, decode([]byte{0x41, 'x'}, &root))
		require.Equal(t, "shadowing:x", root.TestShadowingExported.Value)
	})

	// The decoder cannot tell whether TestDeclaringHolderExported declares
	// the method or gets it from its nil interface. Decode calls the method
	// directly, as before. As a field, the struct is decoded by its fields.
	t.Run("declared method beside a nil interface", func(t *testing.T) {
		var root struct{ TestDeclaringHolderExported }
		require.NoError(t, decode([]byte{0x41, 'x'}, &root))
		require.Equal(t, "declaring:x", root.V)

		var result struct {
			F struct{ TestDeclaringHolderExported } `maxminddb:"f"`
		}
		data := []byte{0xe1, 0x41, 'f', 0xe1, 0x41, 'V', 0x41, 'x'} // {"f": {"V": "x"}}
		require.NoError(t, decode(data, &result))
		require.Equal(t, "x", result.F.V)
	})

	// Decode calls the method of the value passed to it directly, as
	// before, so the declared method sees the nil pointer.
	t.Run("root calls a declared method directly", func(t *testing.T) {
		var root struct{ TestDeclaringOuterExported }
		require.NoError(t, decode([]byte{0x41, 'x'}, &root))
		require.True(t, root.SawNil)
		require.Nil(t, root.TestInnerExported)
	})

	t.Run("embedded interface holding a nil pointer", func(t *testing.T) {
		var result struct {
			F struct{ Unmarshaler } `maxminddb:"f"`
		}
		result.F.Unmarshaler = (*TestInnerExported)(nil)
		data := []byte{0xe1, 0x41, 'f', 0xe0} // {"f": {}}
		require.NoError(t, decode(data, &result))
	})

	// As a field, the decoder cannot tell that TestDeclaringOuterExported
	// declares the method, so it does not set the pointer inside it.
	t.Run("field does not set a pointer below a declared method", func(t *testing.T) {
		var result struct {
			F struct{ TestDeclaringOuterExported } `maxminddb:"f"`
		}
		require.ErrorContains(t, decode(stringData, &result), "cannot unmarshal")
		require.Nil(t, result.F.TestInnerExported)
	})

	t.Run("embedded interface holding a struct with a nil pointer", func(t *testing.T) {
		var result struct {
			F struct{ Unmarshaler } `maxminddb:"f"`
		}
		result.F.Unmarshaler = &TestOuterExported{}
		data := []byte{0xe1, 0x41, 'f', 0xe0} // {"f": {}}
		require.NoError(t, decode(data, &result))
	})

	t.Run("embedded interface holding a ready struct", func(t *testing.T) {
		var result struct {
			F struct{ Unmarshaler } `maxminddb:"f"`
		}
		inner := &TestInnerExported{}
		result.F.Unmarshaler = &TestOuterExported{TestInnerExported: inner}
		require.NoError(t, decode(stringData, &result))
		require.Equal(t, want, inner)
	})

	t.Run("unexported alias of an anonymous struct", func(t *testing.T) {
		var result struct {
			hiddenAnon `maxminddb:"f"`

			// This field blocks the promotion of hiddenAnon's method.
			UnmarshalMaxMindDB int
		}
		data := []byte{0xe1, 0x41, 'f', 0xe1, 0x41, 'V', 0x41, 'x'} // {"f": {"V": "x"}}
		require.NoError(t, decode(data, &result))
		require.Equal(t, "x", result.V)
	})
}

type hiddenAnon = struct {
	TestInnerExported

	V string
}

// TestNestedUnmarshaler tests that UnmarshalMaxMindDB is called for nested struct fields.
func TestNestedUnmarshaler(t *testing.T) {
	// Outer type without UnmarshalMaxMindDB
	type Outer struct {
		Field testInnerNested
		Name  string
	}

	// Create test data: a map with "Field" -> "test" and "Name" -> "example"
	data := []byte{
		// Map with 2 items
		0xe2,
		// Key "Field"
		0x45, 'F', 'i', 'e', 'l', 'd',
		// Value "test" (string)
		0x44, 't', 'e', 's', 't',
		// Key "Name"
		0x44, 'N', 'a', 'm', 'e',
		// Value "example" (string)
		0x47, 'e', 'x', 'a', 'm', 'p', 'l', 'e',
	}

	t.Run("nested field with UnmarshalMaxMindDB", func(t *testing.T) {
		d := New(data)
		var result Outer

		err := d.Decode(0, &result)
		require.NoError(t, err)

		// Check that custom unmarshaler WAS called for nested field
		require.True(
			t,
			result.Field.custom,
			"Custom unmarshaler should be called for nested fields",
		)
		require.Equal(t, "custom:test", result.Field.Value)
		require.Equal(t, "example", result.Name)
	})
}

type topLevelValidationUnmarshaler struct {
	Value string
}

func (topLevelValidationUnmarshaler) UnmarshalMaxMindDB(*Decoder) error {
	panic("non-pointer top-level unmarshaler should not be called")
}

type topLevelPointerUnmarshaler struct {
	Value string
}

func (u *topLevelPointerUnmarshaler) UnmarshalMaxMindDB(d *Decoder) error {
	value, err := d.ReadString()
	if err != nil {
		return err
	}
	u.Value = "custom:" + value
	return nil
}

type cursorRetainingUnmarshaler struct {
	cursor Cursor
}

func (u *cursorRetainingUnmarshaler) UnmarshalMaxMindDB(d *Decoder) error {
	cursor := d.Cursor()
	_, next, err := cursor.ReadString()
	if err != nil {
		return err
	}
	if err := d.Advance(next); err != nil {
		return err
	}
	u.cursor = cursor
	return nil
}

func assertRetainedCursorReadsString(
	t *testing.T,
	unmarshaler cursorRetainingUnmarshaler,
) {
	t.Helper()
	value, _, err := unmarshaler.cursor.ReadString()
	require.NoError(t, err)
	require.Equal(t, "Foo", value)
}

func TestLegacyUnmarshalerRetainedCursorHasStableBacking(t *testing.T) {
	data := []byte{0x43, 'F', 'o', 'o'}

	t.Run("reflection", func(t *testing.T) {
		decoder := New(data)
		var result cursorRetainingUnmarshaler
		require.NoError(t, decoder.Decode(0, &result))
		assertRetainedCursorReadsString(t, result)
	})

	t.Run("budgeted reflection", func(t *testing.T) {
		decoder := New(data)
		var result cursorRetainingUnmarshaler
		require.NoError(t, decoder.DecodeWithBudget(0, &result))
		assertRetainedCursorReadsString(t, result)
	})

	t.Run("nested reflection", func(t *testing.T) {
		type outer struct {
			Field cursorRetainingUnmarshaler `maxminddb:"field"`
		}
		nestedData := []byte{
			0xe1,
			0x45, 'f', 'i', 'e', 'l', 'd',
			0x43, 'F', 'o', 'o',
		}
		decoder := New(nestedData)
		var result outer
		require.NoError(t, decoder.Decode(0, &result))
		assertRetainedCursorReadsString(t, result.Field)
	})

	t.Run("cursor bridge", func(t *testing.T) {
		decoder := NewDecoder(NewDataDecoder(data), 0)
		var result cursorRetainingUnmarshaler
		next, err := decoder.Cursor().Unmarshal(&result)
		require.NoError(t, err)
		require.NoError(t, decoder.Advance(next))
		assertRetainedCursorReadsString(t, result)
	})
}

func TestTopLevelUnmarshalerRequiresNonNilPointer(t *testing.T) {
	d := New([]byte{0x43, 'F', 'o', 'o'})

	var nilPointer *topLevelPointerUnmarshaler
	tests := []struct {
		name  string
		value any
	}{
		{
			name:  "nil interface",
			value: nil,
		},
		{
			name:  "non-pointer value receiver unmarshaler",
			value: topLevelValidationUnmarshaler{},
		},
		{
			name:  "typed nil pointer unmarshaler",
			value: nilPointer,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := d.Decode(0, tc.value)
			require.EqualError(t, err, "result param must be a pointer")
		})
	}
}

func TestTopLevelUnmarshalerStillUsesValidPointer(t *testing.T) {
	d := New([]byte{0x43, 'F', 'o', 'o'})

	var result topLevelPointerUnmarshaler
	require.NoError(t, d.Decode(0, &result))
	require.Equal(t, "custom:Foo", result.Value)
}

type topLevelCursorUnmarshaler struct {
	Value        string
	cursorCalled bool
	legacyCalled bool
}

func (u *topLevelCursorUnmarshaler) UnmarshalMaxMindDB(*Decoder) error {
	u.legacyCalled = true
	panic("legacy unmarshaler should not be called")
}

func (u *topLevelCursorUnmarshaler) UnmarshalMaxMindDBCursor(cursor Cursor) (Cursor, error) {
	value, next, err := cursor.ReadString()
	if err != nil {
		return Cursor{}, err
	}
	u.Value = "cursor:" + value
	u.cursorCalled = true
	return next, nil
}

func TestTopLevelCursorUnmarshalerTakesPriority(t *testing.T) {
	d := New([]byte{0x43, 'F', 'o', 'o'})

	var result topLevelCursorUnmarshaler
	require.NoError(t, d.Decode(0, &result))
	require.Equal(t, "cursor:Foo", result.Value)
	require.True(t, result.cursorCalled)
	require.False(t, result.legacyCalled)
}

type nestedCursorUnmarshaler struct {
	Value        string
	cursorCalled bool
	legacyCalled bool
}

func (u *nestedCursorUnmarshaler) UnmarshalMaxMindDB(*Decoder) error {
	u.legacyCalled = true
	panic("legacy unmarshaler should not be called")
}

func (u *nestedCursorUnmarshaler) UnmarshalMaxMindDBCursor(cursor Cursor) (Cursor, error) {
	value, next, err := cursor.ReadString()
	if err != nil {
		return Cursor{}, err
	}
	u.Value = "cursor:" + value
	u.cursorCalled = true
	return next, nil
}

func TestNestedCursorUnmarshalerTakesPriority(t *testing.T) {
	type outer struct {
		Value nestedCursorUnmarshaler `maxminddb:"value"`
	}
	data := []byte{0xe1, 0x45, 'v', 'a', 'l', 'u', 'e', 0x43, 'F', 'o', 'o'}

	d := New(data)
	var result outer
	require.NoError(t, d.Decode(0, &result))
	require.Equal(t, "cursor:Foo", result.Value.Value)
	require.True(t, result.Value.cursorCalled)
	require.False(t, result.Value.legacyCalled)
}

type cursorMarkedString string

func (value *cursorMarkedString) UnmarshalMaxMindDBCursor(cursor Cursor) (Cursor, error) {
	decoded, next, err := cursor.ReadString()
	if err == nil {
		*value = cursorMarkedString("cursor:" + decoded)
	}
	return next, err
}

func TestCursorUnmarshalerForNamedPrimitiveValuesAndPointers(t *testing.T) {
	t.Run("nested method sets", func(t *testing.T) {
		type record struct {
			Value   cursorMarkedString  `maxminddb:"value"`
			Pointer *cursorMarkedString `maxminddb:"pointer"`
			After   string              `maxminddb:"after"`
		}
		data := []byte{
			0xe3,
			0x45, 'v', 'a', 'l', 'u', 'e', 0x43, 'o', 'n', 'e',
			0x47, 'p', 'o', 'i', 'n', 't', 'e', 'r', 0x43, 't', 'w', 'o',
			0x45, 'a', 'f', 't', 'e', 'r', 0x44, 'd', 'o', 'n', 'e',
		}

		var result record
		decoder := New(data)
		require.NoError(t, decoder.Decode(0, &result))
		require.Equal(t, cursorMarkedString("cursor:one"), result.Value)
		require.NotNil(t, result.Pointer)
		require.Equal(t, cursorMarkedString("cursor:two"), *result.Pointer)
		require.Equal(t, "done", result.After)
	})

	t.Run("successor", func(t *testing.T) {
		decoder := NewDecoder(NewDataDecoder([]byte{
			0x43, 'o', 'n', 'e',
			0x44, 'd', 'o', 'n', 'e',
		}), 0)
		var value cursorMarkedString
		next, err := decoder.Cursor().UnmarshalCursor(&value)
		require.NoError(t, err)
		require.Equal(t, cursorMarkedString("cursor:one"), value)
		require.NoError(t, decoder.Advance(next))
		trailing, err := decoder.ReadString()
		require.NoError(t, err)
		require.Equal(t, "done", trailing)
	})
}

type returningCursorUnmarshaler struct {
	next                Cursor
	err                 error
	sameDecoderUnproven bool
}

func (u *returningCursorUnmarshaler) UnmarshalMaxMindDBCursor(
	cursor Cursor,
) (Cursor, error) {
	if u.sameDecoderUnproven {
		return Cursor{decoder: cursor.decoder, offset: cursor.offset}, u.err
	}
	return u.next, u.err
}

func TestCursorUnmarshalerRejectsInvalidSuccessor(t *testing.T) {
	data := []byte{0x41, 'a', 0x41, 'b', 0x20, 0}
	d := New(data)
	foreign := New(data)
	_, unrelated, err := (Cursor{decoder: d.callbackDataDecoder(), offset: 2}).ReadString()
	require.NoError(t, err)
	tests := []struct {
		name                string
		offset              uint
		next                Cursor
		sameDecoderUnproven bool
		want                string
	}{
		{name: "zero cursor", want: "cursor from another decoder"},
		{
			name: "foreign cursor",
			next: Cursor{decoder: &foreign.DataDecoder, offset: 2, originToken: 1},
			want: "cursor from another decoder",
		},
		{
			name:                "unchanged direct cursor",
			sameDecoderUnproven: true,
			want:                "did not return the successor",
		},
		{
			name:                "unchanged pointer cursor",
			offset:              4,
			sameDecoderUnproven: true,
			want:                "did not return the successor",
		},
		{
			name:                "unchanged maximum offset",
			offset:              ^uint(0),
			sameDecoderUnproven: true,
			want:                "did not return the successor",
		},
		{name: "unrelated successor", next: unrelated, want: "did not return the successor"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for _, path := range []string{"reflection", "cursor"} {
				t.Run(path, func(t *testing.T) {
					var err error
					result := returningCursorUnmarshaler{
						next:                tt.next,
						sameDecoderUnproven: tt.sameDecoderUnproven,
					}
					if path == "reflection" {
						err = d.Decode(tt.offset, &result)
					} else {
						cursor := Cursor{decoder: d.callbackDataDecoder(), offset: tt.offset}
						var next Cursor
						next, err = cursor.UnmarshalCursor(&result)
						require.Zero(t, next)
					}
					require.ErrorContains(t, err, tt.want)
				})
			}
		})
	}
}

func TestCursorUnmarshalerAcceptsReadSuccessor(t *testing.T) {
	d := NewDecoder(NewDataDecoder([]byte{0x41, 'a', 0x41, 'b', 0x20, 0}), 0)
	for _, offset := range []uint{0, 4} {
		cursor := d.CursorAt(offset)
		_, next, err := cursor.ReadString()
		require.NoError(t, err)
		value := returningCursorUnmarshaler{next: next}
		got, err := cursor.UnmarshalCursor(&value)
		require.NoError(t, err)
		require.Equal(t, next, got)
	}
}

func TestTopLevelCursorUnmarshalerPreservesError(t *testing.T) {
	d := New([]byte{0x43, 'F', 'o', 'o'})
	want := errors.New("custom cursor error")
	result := returningCursorUnmarshaler{err: want}
	require.ErrorIs(t, d.Decode(0, &result), want)
}

func TestCursorUnmarshalerRejectsInvalidSuccessorAndRollsBackPointer(t *testing.T) {
	type outer struct {
		Value *returningCursorUnmarshaler `maxminddb:"value"`
	}
	data := []byte{0xe1, 0x45, 'v', 'a', 'l', 'u', 'e', 0x43, 'F', 'o', 'o'}

	d := New(data)
	var result outer
	err := d.Decode(0, &result)
	require.ErrorContains(t, err, "cursor from another decoder")
	require.Nil(t, result.Value)
}

// testInnerPointer with UnmarshalMaxMindDB for pointer test.
type testInnerPointer struct {
	Value  string
	custom bool
}

func (i *testInnerPointer) UnmarshalMaxMindDB(d *Decoder) error {
	i.custom = true
	str, err := d.ReadString()
	if err != nil {
		return err
	}
	i.Value = "ptr:" + str
	return nil
}

// TestNestedUnmarshalerPointer tests UnmarshalMaxMindDB with pointer fields.
func TestNestedUnmarshalerPointer(t *testing.T) {
	type Outer struct {
		Field *testInnerPointer
		Name  string
	}

	// Test data
	data := []byte{
		// Map with 2 items
		0xe2,
		// Key "Field"
		0x45, 'F', 'i', 'e', 'l', 'd',
		// Value "test"
		0x44, 't', 'e', 's', 't',
		// Key "Name"
		0x44, 'N', 'a', 'm', 'e',
		// Value "example"
		0x47, 'e', 'x', 'a', 'm', 'p', 'l', 'e',
	}

	t.Run("pointer field with UnmarshalMaxMindDB", func(t *testing.T) {
		d := New(data)
		var result Outer
		err := d.Decode(0, &result)
		require.NoError(t, err)

		// The pointer should be created and unmarshaled with custom unmarshaler
		require.NotNil(t, result.Field)
		require.True(
			t,
			result.Field.custom,
			"Custom unmarshaler should be called for pointer fields",
		)
		require.Equal(t, "ptr:test", result.Field.Value)
		require.Equal(t, "example", result.Name)
	})
}

// testItem with UnmarshalMaxMindDB for slice test.
type testItem struct {
	ID     int
	custom bool
}

func (item *testItem) UnmarshalMaxMindDB(d *Decoder) error {
	item.custom = true
	id, err := d.ReadUint32()
	if err != nil {
		return err
	}
	item.ID = int(id) * 2
	return nil
}

// TestNestedUnmarshalerInSlice tests UnmarshalMaxMindDB for slice elements.
func TestNestedUnmarshalerInSlice(t *testing.T) {
	type Container struct {
		Items []testItem
	}

	// Test data: a map with "Items" -> [1, 2, 3]
	data := []byte{
		// Map with 1 item (KindMap=7 << 5 | size=1)
		0xe1,
		// Key "Items" (KindString=2 << 5 | size=5)
		0x45, 'I', 't', 'e', 'm', 's',
		// Slice with 3 items - KindSlice=11, which is > 7, so we need extended type
		// Extended type: ctrl_byte = (KindExtended << 5) | size = (0 << 5) | 3 = 0x03
		// Next byte: KindSlice - 7 = 11 - 7 = 4
		0x03, 0x04,
		// Value 1 (KindUint32=6 << 5 | size=1)
		0xc1, 0x01,
		// Value 2 (KindUint32=6 << 5 | size=1)
		0xc1, 0x02,
		// Value 3 (KindUint32=6 << 5 | size=1)
		0xc1, 0x03,
	}

	t.Run("slice elements with UnmarshalMaxMindDB", func(t *testing.T) {
		d := New(data)
		var result Container
		err := d.Decode(0, &result)
		require.NoError(t, err)

		require.Len(t, result.Items, 3)
		// With custom unmarshaler, values should be doubled
		require.True(
			t,
			result.Items[0].custom,
			"Custom unmarshaler should be called for slice elements",
		)
		require.Equal(t, 2, result.Items[0].ID) // 1 * 2
		require.Equal(t, 4, result.Items[1].ID) // 2 * 2
		require.Equal(t, 6, result.Items[2].ID) // 3 * 2
	})
}

// testValue with UnmarshalMaxMindDB for map test.
type testValue struct {
	Data   string
	custom bool
}

func (v *testValue) UnmarshalMaxMindDB(d *Decoder) error {
	v.custom = true
	str, err := d.ReadString()
	if err != nil {
		return err
	}
	v.Data = "map:" + str
	return nil
}

// TestNestedUnmarshalerInMap tests UnmarshalMaxMindDB for map values.
func TestNestedUnmarshalerInMap(t *testing.T) {
	// Test data: {"key1": "value1", "key2": "value2"}
	data := []byte{
		// Map with 2 items
		0xe2,
		// Key "key1"
		0x44, 'k', 'e', 'y', '1',
		// Value "value1"
		0x46, 'v', 'a', 'l', 'u', 'e', '1',
		// Key "key2"
		0x44, 'k', 'e', 'y', '2',
		// Value "value2"
		0x46, 'v', 'a', 'l', 'u', 'e', '2',
	}

	t.Run("map values with UnmarshalMaxMindDB", func(t *testing.T) {
		d := New(data)
		var result map[string]testValue
		err := d.Decode(0, &result)
		require.NoError(t, err)

		require.Len(t, result, 2)
		require.True(t, result["key1"].custom, "Custom unmarshaler should be called for map values")
		require.Equal(t, "map:value1", result["key1"].Data)
		require.Equal(t, "map:value2", result["key2"].Data)
	})
}

// testMapIterator uses ReadMap() iterator to simulate mmdbtype.Map behavior.
type testMapIterator struct {
	Values map[string]string
	custom bool
}

func (m *testMapIterator) UnmarshalMaxMindDB(d *Decoder) error {
	m.custom = true
	iter, size, err := d.ReadMap()
	if err != nil {
		return err
	}

	m.Values = make(map[string]string, size)
	for key, iterErr := range iter {
		if iterErr != nil {
			return iterErr
		}

		// Read the value as a string
		value, err := d.ReadString()
		if err != nil {
			return err
		}

		m.Values[string(key)] = value
	}
	return nil
}

// TestCustomUnmarshalerWithIterator tests that custom unmarshalers using iterators
// work correctly in struct fields. This reproduces the original "no next offset available"
// issue that occurred when mmdbtype.Map was used in structs.
func TestCustomUnmarshalerWithIterator(t *testing.T) {
	type Record struct {
		Name     string
		Location testMapIterator // This field uses ReadMap() iterator
		Country  string
	}

	data := []byte{
		// Map with 3 items
		0xe3,
		// Key "Name"
		0x44, 'N', 'a', 'm', 'e',
		// Value "Test" (string)
		0x44, 'T', 'e', 's', 't',
		// Key "Location"
		0x48, 'L', 'o', 'c', 'a', 't', 'i', 'o', 'n',
		// Value: Map with 2 items (latitude and longitude)
		0xe2,
		// Key "lat"
		0x43, 'l', 'a', 't',
		// Value "40.7"
		0x44, '4', '0', '.', '7',
		// Key "lng"
		0x43, 'l', 'n', 'g',
		// Value "-74.0"
		0x45, '-', '7', '4', '.', '0',
		// Key "Country"
		0x47, 'C', 'o', 'u', 'n', 't', 'r', 'y',
		// Value "US"
		0x42, 'U', 'S',
	}

	d := New(data)
	var result Record

	err := d.Decode(0, &result)
	require.NoError(t, err)

	require.Equal(t, "Test", result.Name)
	assert.True(t, result.Location.custom, "Custom unmarshaler should be called")
	assert.Len(t, result.Location.Values, 2)
	assert.Equal(t, "40.7", result.Location.Values["lat"])
	assert.Equal(t, "-74.0", result.Location.Values["lng"])
	assert.Equal(t, "US", result.Country)
}

type testInterfaceUnmarshaler struct {
	Value  string
	custom bool
}

func (u *testInterfaceUnmarshaler) UnmarshalMaxMindDB(d *Decoder) error {
	u.custom = true
	value, err := d.ReadString()
	if err != nil {
		return err
	}
	u.Value = "interface:" + value
	return nil
}

func TestPreinitializedInterfaceFieldUsesUnmarshaler(t *testing.T) {
	type Record struct {
		Field any `maxminddb:"field"`
	}

	data := []byte{
		0xe1,
		0x45, 'f', 'i', 'e', 'l', 'd',
		0x44, 't', 'e', 's', 't',
	}

	inner := &testInterfaceUnmarshaler{}
	result := Record{Field: inner}
	d := New(data)
	require.NoError(t, d.Decode(0, &result))
	assert.Same(t, inner, result.Field)
	assert.True(t, inner.custom)
	assert.Equal(t, "interface:test", inner.Value)
}

// markedString and friends below are named primitive types implementing
// UnmarshalMaxMindDB with a transform whose output is distinguishable
// from the raw decoded value. If the fast path in tryFastDecodeTyped
// bypasses the unmarshaler, the field decodes to the raw value; if the
// slow path runs, it decodes to the transformed value.

type markedString string

func (m *markedString) UnmarshalMaxMindDB(d *Decoder) error {
	s, err := d.ReadString()
	if err != nil {
		return err
	}
	*m = markedString("X:" + s)
	return nil
}

type markedBool bool

func (m *markedBool) UnmarshalMaxMindDB(d *Decoder) error {
	b, err := d.ReadBool()
	if err != nil {
		return err
	}
	*m = markedBool(!b)
	return nil
}

type markedUint uint

func (m *markedUint) UnmarshalMaxMindDB(d *Decoder) error {
	n, err := d.ReadUint64()
	if err != nil {
		return err
	}
	*m = markedUint(n) + 1000
	return nil
}

type markedUint16 uint16

func (m *markedUint16) UnmarshalMaxMindDB(d *Decoder) error {
	n, err := d.ReadUint16()
	if err != nil {
		return err
	}
	*m = markedUint16(n) + 1000
	return nil
}

type markedUint32 uint32

func (m *markedUint32) UnmarshalMaxMindDB(d *Decoder) error {
	n, err := d.ReadUint32()
	if err != nil {
		return err
	}
	*m = markedUint32(n) + 1000
	return nil
}

type markedUint64 uint64

func (m *markedUint64) UnmarshalMaxMindDB(d *Decoder) error {
	n, err := d.ReadUint64()
	if err != nil {
		return err
	}
	*m = markedUint64(n) + 1000
	return nil
}

type markedInt32 int32

func (m *markedInt32) UnmarshalMaxMindDB(d *Decoder) error {
	n, err := d.ReadInt32()
	if err != nil {
		return err
	}
	*m = markedInt32(n) + 1000
	return nil
}

type markedFloat32 float32

func (m *markedFloat32) UnmarshalMaxMindDB(d *Decoder) error {
	f, err := d.ReadFloat32()
	if err != nil {
		return err
	}
	*m = markedFloat32(-f)
	return nil
}

type markedFloat64 float64

func (m *markedFloat64) UnmarshalMaxMindDB(d *Decoder) error {
	f, err := d.ReadFloat64()
	if err != nil {
		return err
	}
	*m = markedFloat64(-f)
	return nil
}

// TestFastPathPreservesUnmarshalerForNamedTypes guards every fast-path
// kind against a regression where decodeStruct's isFastType
// short-circuit runs before the checkUnmarshaler branch and silently
// bypasses UnmarshalMaxMindDB on named primitive fields. The hazard
// applies to String, Bool, Uint, Uint16/32/64, and Float64 — and to
// pointers to each (isFastDecodeType recurses through Pointer).
func TestFastPathPreservesUnmarshalerForNamedTypes(t *testing.T) {
	mapPrefix := []byte{0xe1, 0x41, 'v'} // map size 1, key "v"
	wrap := func(value ...byte) []byte {
		return slices.Concat(mapPrefix, value)
	}

	cases := []struct {
		name       string
		data       []byte
		runValue   func(t *testing.T, data []byte)
		runPointer func(t *testing.T, data []byte)
	}{
		{
			name: "string",
			data: wrap(0x43, 'f', 'o', 'o'),
			runValue: func(t *testing.T, data []byte) {
				type record struct {
					V markedString `maxminddb:"v"`
				}
				var r record
				d := New(data)
				require.NoError(t, d.Decode(0, &r))
				require.Equal(t, markedString("X:foo"), r.V)
			},
			runPointer: func(t *testing.T, data []byte) {
				type record struct {
					V *markedString `maxminddb:"v"`
				}
				var r record
				d := New(data)
				require.NoError(t, d.Decode(0, &r))
				require.NotNil(t, r.V)
				require.Equal(t, markedString("X:foo"), *r.V)
			},
		},
		{
			name: "bool",
			// extended (high=0), size=1; kind byte 7 means Kind(7+7)=14=Bool; size=1 -> true
			data: wrap(0x01, 0x07),
			runValue: func(t *testing.T, data []byte) {
				type record struct {
					V markedBool `maxminddb:"v"`
				}
				var r record
				d := New(data)
				require.NoError(t, d.Decode(0, &r))
				require.Equal(t, markedBool(false), r.V)
			},
			runPointer: func(t *testing.T, data []byte) {
				type record struct {
					V *markedBool `maxminddb:"v"`
				}
				var r record
				d := New(data)
				require.NoError(t, d.Decode(0, &r))
				require.NotNil(t, r.V)
				require.Equal(t, markedBool(false), *r.V)
			},
		},
		{
			name: "uint",
			// extended, size=1; kind byte 2 -> Kind(9)=Uint64; value 42
			data: wrap(0x01, 0x02, 0x2a),
			runValue: func(t *testing.T, data []byte) {
				type record struct {
					V markedUint `maxminddb:"v"`
				}
				var r record
				d := New(data)
				require.NoError(t, d.Decode(0, &r))
				require.Equal(t, markedUint(1042), r.V)
			},
			runPointer: func(t *testing.T, data []byte) {
				type record struct {
					V *markedUint `maxminddb:"v"`
				}
				var r record
				d := New(data)
				require.NoError(t, d.Decode(0, &r))
				require.NotNil(t, r.V)
				require.Equal(t, markedUint(1042), *r.V)
			},
		},
		{
			name: "uint16",
			data: wrap(0xa1, 0x2a), // KindUint16, size=1, value 42
			runValue: func(t *testing.T, data []byte) {
				type record struct {
					V markedUint16 `maxminddb:"v"`
				}
				var r record
				d := New(data)
				require.NoError(t, d.Decode(0, &r))
				require.Equal(t, markedUint16(1042), r.V)
			},
			runPointer: func(t *testing.T, data []byte) {
				type record struct {
					V *markedUint16 `maxminddb:"v"`
				}
				var r record
				d := New(data)
				require.NoError(t, d.Decode(0, &r))
				require.NotNil(t, r.V)
				require.Equal(t, markedUint16(1042), *r.V)
			},
		},
		{
			name: "uint32",
			data: wrap(0xc1, 0x2a), // KindUint32, size=1, value 42
			runValue: func(t *testing.T, data []byte) {
				type record struct {
					V markedUint32 `maxminddb:"v"`
				}
				var r record
				d := New(data)
				require.NoError(t, d.Decode(0, &r))
				require.Equal(t, markedUint32(1042), r.V)
			},
			runPointer: func(t *testing.T, data []byte) {
				type record struct {
					V *markedUint32 `maxminddb:"v"`
				}
				var r record
				d := New(data)
				require.NoError(t, d.Decode(0, &r))
				require.NotNil(t, r.V)
				require.Equal(t, markedUint32(1042), *r.V)
			},
		},
		{
			name: "uint64",
			data: wrap(0x01, 0x02, 0x2a), // extended Uint64, size=1, value 42
			runValue: func(t *testing.T, data []byte) {
				type record struct {
					V markedUint64 `maxminddb:"v"`
				}
				var r record
				d := New(data)
				require.NoError(t, d.Decode(0, &r))
				require.Equal(t, markedUint64(1042), r.V)
			},
			runPointer: func(t *testing.T, data []byte) {
				type record struct {
					V *markedUint64 `maxminddb:"v"`
				}
				var r record
				d := New(data)
				require.NoError(t, d.Decode(0, &r))
				require.NotNil(t, r.V)
				require.Equal(t, markedUint64(1042), *r.V)
			},
		},
		{
			name: "int32",
			data: wrap(0x01, 0x01, 0x2a), // extended Int32, size=1, value 42
			runValue: func(t *testing.T, data []byte) {
				type record struct {
					V markedInt32 `maxminddb:"v"`
				}
				var r record
				d := New(data)
				require.NoError(t, d.Decode(0, &r))
				require.Equal(t, markedInt32(1042), r.V)
			},
			runPointer: func(t *testing.T, data []byte) {
				type record struct {
					V *markedInt32 `maxminddb:"v"`
				}
				var r record
				d := New(data)
				require.NoError(t, d.Decode(0, &r))
				require.NotNil(t, r.V)
				require.Equal(t, markedInt32(1042), *r.V)
			},
		},
		{
			name: "float32",
			data: wrap(0x04, 0x08, 0x3f, 0x80, 0x00, 0x00),
			runValue: func(t *testing.T, data []byte) {
				type record struct {
					V markedFloat32 `maxminddb:"v"`
				}
				var r record
				d := New(data)
				require.NoError(t, d.Decode(0, &r))
				require.InDelta(t, -1, float64(r.V), 0)
			},
			runPointer: func(t *testing.T, data []byte) {
				type record struct {
					V *markedFloat32 `maxminddb:"v"`
				}
				var r record
				d := New(data)
				require.NoError(t, d.Decode(0, &r))
				require.NotNil(t, r.V)
				require.InDelta(t, -1, float64(*r.V), 0)
			},
		},
		{
			name: "float64",
			// KindFloat64 (high=3), size=8; IEEE 754 of 3.14159265359
			data: wrap(0x68, 0x40, 0x09, 0x21, 0xfb, 0x54, 0x44, 0x2e, 0xea),
			runValue: func(t *testing.T, data []byte) {
				type record struct {
					V markedFloat64 `maxminddb:"v"`
				}
				var r record
				d := New(data)
				require.NoError(t, d.Decode(0, &r))
				require.InDelta(t, -3.14159265359, float64(r.V), 1e-9)
			},
			runPointer: func(t *testing.T, data []byte) {
				type record struct {
					V *markedFloat64 `maxminddb:"v"`
				}
				var r record
				d := New(data)
				require.NoError(t, d.Decode(0, &r))
				require.NotNil(t, r.V)
				require.InDelta(t, -3.14159265359, float64(*r.V), 1e-9)
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name+"/value", func(t *testing.T) { tc.runValue(t, tc.data) })
		t.Run(tc.name+"/pointer", func(t *testing.T) { tc.runPointer(t, tc.data) })
	}
}

func TestContainerFastPathPreservesUnmarshalers(t *testing.T) {
	t.Run("legacy slice values", func(t *testing.T) {
		data := []byte{0x02, 0x04, 0x43, 'o', 'n', 'e', 0x43, 't', 'w', 'o'}
		var result []markedString
		decoder := New(data)
		require.NoError(t, decoder.Decode(0, &result))
		require.Equal(t, []markedString{"X:one", "X:two"}, result)
	})

	t.Run("legacy pointer slice values", func(t *testing.T) {
		data := []byte{0x01, 0x04, 0x43, 'o', 'n', 'e'}
		var result []*markedString
		decoder := New(data)
		require.NoError(t, decoder.Decode(0, &result))
		require.Len(t, result, 1)
		require.NotNil(t, result[0])
		require.Equal(t, markedString("X:one"), *result[0])
	})

	t.Run("cursor map values", func(t *testing.T) {
		data := []byte{0xe1, 0x41, 'k', 0x43, 'o', 'n', 'e'}
		var result map[string]cursorMarkedString
		decoder := New(data)
		require.NoError(t, decoder.Decode(0, &result))
		require.Equal(t, map[string]cursorMarkedString{"k": "cursor:one"}, result)
	})
}

func TestTopLevelMultiPointerPreservesUnmarshaler(t *testing.T) {
	var result **markedString
	decoder := New([]byte{0x43, 'o', 'n', 'e'})
	require.NoError(t, decoder.Decode(0, &result))
	require.NotNil(t, result)
	require.NotNil(t, *result)
	require.Equal(t, markedString("X:one"), **result)
}

func TestPreinitializedPointerToInterfaceFieldUsesUnmarshaler(t *testing.T) {
	type Record struct {
		Field *any `maxminddb:"field"`
	}

	data := []byte{
		0xe1,
		0x45, 'f', 'i', 'e', 'l', 'd',
		0x44, 't', 'e', 's', 't',
	}

	inner := &testInterfaceUnmarshaler{}
	holder := any(inner)
	result := Record{Field: &holder}
	d := New(data)
	require.NoError(t, d.Decode(0, &result))
	require.NotNil(t, result.Field)
	assert.Same(t, inner, (*result.Field).(*testInterfaceUnmarshaler))
	assert.True(t, inner.custom)
	assert.Equal(t, "interface:test", inner.Value)
}

// TestCursorExported has a CursorUnmarshaler method.
type TestCursorExported struct{ Value string }

func (v *TestCursorExported) UnmarshalMaxMindDBCursor(cursor Cursor) (Cursor, error) {
	str, next, err := cursor.ReadString()
	v.Value = "cursor:" + str
	return next, err
}

// TestDecodeRootPromotedUnmarshalerNilEmbedded checks the destination of
// Decode itself. Its unmarshaler comes through a nil embedded pointer, and
// Decode must set the pointer before it calls the method.
func TestDecodeRootPromotedUnmarshalerNilEmbedded(t *testing.T) {
	var got struct{ *TestInnerExported }
	d := New([]byte{0x41, 'x'})
	require.NoError(t, d.Decode(0, &got))
	require.Equal(t, &TestInnerExported{Value: "custom:x", custom: true}, got.TestInnerExported)

	// The method fails on a map, and Decode resets the pointer that it set.
	got.TestInnerExported = nil
	d = New([]byte{0xe0})
	require.Error(t, d.Decode(0, &got))
	require.Nil(t, got.TestInnerExported)

	// Decode does not reset a pointer that the caller set.
	inner := &TestInnerExported{}
	got.TestInnerExported = inner
	d = New([]byte{0xe0})
	require.Error(t, d.Decode(0, &got))
	require.Same(t, inner, got.TestInnerExported)
}

// RootReplacingLegacy and RootReplacingCursor run replaceRootPointer and then
// fail.
type (
	RootReplacingLegacy struct{ Marker int }
	RootReplacingCursor struct{ Marker int }
)

var (
	errRootReplacing   = errors.New("root unmarshaler failed")
	replaceRootPointer func()
)

func (*RootReplacingLegacy) UnmarshalMaxMindDB(*Decoder) error {
	replaceRootPointer()
	return errRootReplacing
}

func (*RootReplacingCursor) UnmarshalMaxMindDBCursor(cursor Cursor) (Cursor, error) {
	replaceRootPointer()
	return cursor, errRootReplacing
}

type namedRootExported struct{ *TestInnerExported }

var errNilRootReceiver = errors.New("nil root receiver")

// nilSafeUnexported has an unmarshaler that reports a nil receiver.
type nilSafeUnexported struct{ Value string }

func (v *nilSafeUnexported) UnmarshalMaxMindDB(d *Decoder) error {
	if v == nil {
		return errNilRootReceiver
	}
	value, err := d.ReadString()
	v.Value = value
	return err
}

// AmbiguousOuterExported declares the method and embeds two types that have
// it, so the search for the declaring field gives up inside it.
type AmbiguousOuterExported struct {
	TestInnerExported
	TestDirectExported

	Value string
}

func (o *AmbiguousOuterExported) UnmarshalMaxMindDB(d *Decoder) error {
	value, err := d.ReadString()
	o.Value = value
	return err
}

// selfHoldingExported can hold itself in its embedded interface.
type selfHoldingExported struct{ Unmarshaler }

func TestDecodeRootPromotedUnmarshalerCases(t *testing.T) {
	t.Run("cursor unmarshaler", func(t *testing.T) {
		var got struct{ *TestCursorExported }
		d := New([]byte{0x41, 'x'})
		require.NoError(t, d.Decode(0, &got))
		require.Equal(t, &TestCursorExported{Value: "cursor:x"}, got.TestCursorExported)

		got.TestCursorExported = nil
		d = New([]byte{0xe0})
		require.Error(t, d.Decode(0, &got))
		require.Nil(t, got.TestCursorExported)
	})

	t.Run("replacement by a failing legacy unmarshaler stays", func(t *testing.T) {
		var got struct{ *RootReplacingLegacy }
		replacement := &RootReplacingLegacy{Marker: 7}
		replaceRootPointer = func() { got.RootReplacingLegacy = replacement }
		d := New([]byte{0x41, 'x'})
		require.ErrorIs(t, d.Decode(0, &got), errRootReplacing)
		require.Same(t, replacement, got.RootReplacingLegacy)
	})

	t.Run("replacement by a failing cursor unmarshaler stays", func(t *testing.T) {
		var got struct{ *RootReplacingCursor }
		replacement := &RootReplacingCursor{Marker: 7}
		replaceRootPointer = func() { got.RootReplacingCursor = replacement }
		d := New([]byte{0x41, 'x'})
		require.ErrorIs(t, d.Decode(0, &got), errRootReplacing)
		require.Same(t, replacement, got.RootReplacingCursor)
	})

	// The type of the embedded pointer declares the method and embeds a nil
	// pointer to a type that has it too. Decode sets only the first pointer.
	t.Run("type that declares the method and embeds one", func(t *testing.T) {
		var got struct{ *TestDeclaringOuterExported }
		d := New([]byte{0x41, 'x'})
		require.NoError(t, d.Decode(0, &got))
		require.NotNil(t, got.TestDeclaringOuterExported)
		require.True(t, got.SawNil)
		require.Nil(t, got.TestInnerExported)
	})

	t.Run("type that declares the method and embeds two", func(t *testing.T) {
		var got struct{ *AmbiguousOuterExported }
		d := New([]byte{0x41, 'x'})
		require.NoError(t, d.Decode(0, &got))
		require.Equal(t, "x", got.Value)
	})

	// The struct has both methods. The decoder calls the cursor method, so
	// Decode must set the second pointer and leave the first one.
	t.Run("pointer of the method that the decoder calls", func(t *testing.T) {
		var got struct {
			*TestInnerExported
			*TestCursorExported
		}
		d := New([]byte{0x41, 'x'})
		require.NoError(t, d.Decode(0, &got))
		require.Nil(t, got.TestInnerExported)
		require.Equal(t, &TestCursorExported{Value: "cursor:x"}, got.TestCursorExported)
	})

	// Reflection cannot set an unexported embedded pointer, so the method
	// runs on the nil pointer.
	t.Run("unexported embedded pointer", func(t *testing.T) {
		var got struct{ *nilSafeUnexported }
		d := New([]byte{0x41, 'x'})
		require.ErrorIs(t, d.Decode(0, &got), errNilRootReceiver)
		require.Nil(t, got.nilSafeUnexported)
	})

	// Two embedded fields have the method, and the decoder cannot tell that
	// Go takes the method that TestShadowingExported declares. It sets no
	// pointer, and the method runs on the nil pointer.
	t.Run("two embedded fields that have the method", func(t *testing.T) {
		var got struct {
			*TestShadowingExported
			TestWrapperExported
		}
		d := New([]byte{0x41, 'x'})
		require.Panics(t, func() { _ = d.Decode(0, &got) })
		require.Nil(t, got.TestShadowingExported)

		got.TestShadowingExported = &TestShadowingExported{}
		d = New([]byte{0x41, 'x'})
		require.NoError(t, d.Decode(0, &got))
		require.Equal(t, "shadowing:x", got.TestShadowingExported.Value)
	})

	// Decode does not prepare a named type. The method runs on the nil
	// pointer, as in earlier releases.
	t.Run("named type", func(t *testing.T) {
		var got namedRootExported
		d := New([]byte{0x41, 'x'})
		require.Panics(t, func() { _ = d.Decode(0, &got) })
		require.Nil(t, got.TestInnerExported)
	})
}

// selfEmbeddingExported embeds a pointer to its own type, so the search for
// a promoted unmarshaler must stop at a bound.
type selfEmbeddingExported struct {
	*selfEmbeddingExported
	*TestInnerExported
}

// TestAnonymousStructPromotedUnmarshalerUsesFieldsWhenUnsure checks unnamed
// structs for which the decoder cannot call a promoted unmarshaler. It must
// decode them by their fields. A string then gives a type error, and no
// method runs on a nil receiver.
func TestAnonymousStructPromotedUnmarshalerUsesFieldsWhenUnsure(t *testing.T) {
	data := []byte{0xe1, 0x41, 'f', 0x41, 'x'} // {"f": "x"}

	t.Run("nil cursor interface before a legacy unmarshaler", func(t *testing.T) {
		var got struct {
			F struct {
				CursorUnmarshaler
				TestInnerExported
			} `maxminddb:"f"`
		}
		d := New(data)
		require.ErrorContains(t, d.Decode(0, &got), "cannot unmarshal x (string) into type struct")
		require.False(t, got.F.custom)
	})

	t.Run("nil cursor pointer before a legacy unmarshaler", func(t *testing.T) {
		var got struct {
			F struct {
				*topLevelCursorUnmarshaler
				TestInnerExported
			} `maxminddb:"f"`
		}
		d := New(data)
		require.ErrorContains(t, d.Decode(0, &got), "cannot unmarshal x (string) into type struct")
		require.Nil(t, got.F.topLevelCursorUnmarshaler)
		require.False(t, got.F.custom)
	})

	t.Run("interface that holds its own struct", func(t *testing.T) {
		holder := &selfHoldingExported{}
		holder.Unmarshaler = holder
		var got struct {
			F struct{ Unmarshaler } `maxminddb:"f"`
		}
		got.F.Unmarshaler = holder
		d := New(data)
		require.ErrorContains(t, d.Decode(0, &got), "cannot unmarshal x (string) into type struct")
		require.Same(t, holder, got.F.Unmarshaler)
	})

	t.Run("struct that embeds a pointer to itself", func(t *testing.T) {
		var got struct {
			F struct{ selfEmbeddingExported } `maxminddb:"f"`
		}
		d := New(data)
		require.ErrorContains(t, d.Decode(0, &got), "cannot unmarshal x (string) into type struct")
		require.Nil(t, got.F.TestInnerExported)
		require.Nil(t, got.F.selfEmbeddingExported.selfEmbeddingExported)
	})
}
