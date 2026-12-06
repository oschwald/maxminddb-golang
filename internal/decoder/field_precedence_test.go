package decoder

import (
	"encoding/hex"
	"math/big"
	"reflect"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/oschwald/maxminddb-golang/v2/internal/mmdberrors"
)

// TestFieldPrecedenceRules tests json/v2 style field precedence behavior.
func TestFieldPrecedenceRules(t *testing.T) {
	// Test data: {"en": "Foo"}
	testData := "e142656e43466f6f"
	testBytes, err := hex.DecodeString(testData)
	require.NoError(t, err)

	t.Run("DirectFieldWinsOverEmbedded", func(t *testing.T) {
		type Embedded struct {
			En string `maxminddb:"en"`
		}
		target := &struct {
			Embedded

			En string `maxminddb:"en"` // Direct field should win
		}{}

		decoder := New(testBytes)
		err := decoder.Decode(0, target)
		require.NoError(t, err)

		assert.Equal(t, "Foo", target.En, "Direct field should be set")
		assert.Empty(t, target.Embedded.En, "Embedded field should not be set due to precedence")
	})

	t.Run("TaggedFieldWinsOverUntagged", func(t *testing.T) {
		type Untagged struct {
			En string // Untagged field
		}
		target := &struct {
			Untagged

			En string `maxminddb:"en"` // Tagged field should win
		}{}

		decoder := New(testBytes)
		err := decoder.Decode(0, target)
		require.NoError(t, err)

		assert.Equal(t, "Foo", target.En, "Tagged field should be set")
		assert.Empty(t, target.Untagged.En, "Untagged field should not be set")
	})

	t.Run("ShallowFieldWinsOverDeep", func(t *testing.T) {
		type DeepNested struct {
			En string `maxminddb:"en"` // Deeper field
		}
		type MiddleNested struct {
			DeepNested
		}
		target := &struct {
			MiddleNested

			En string `maxminddb:"en"` // Shallow field should win
		}{}

		decoder := New(testBytes)
		err := decoder.Decode(0, target)
		require.NoError(t, err)

		assert.Equal(t, "Foo", target.En, "Shallow field should be set")
		assert.Empty(t, target.DeepNested.En, "Deep field should not be set due to precedence")
	})
}

// TestEmbeddedPointerSupport tests support for embedded pointer types.
func TestEmbeddedPointerSupport(t *testing.T) {
	// Test data: {"data": "test"}
	testData := "e144646174614474657374"
	testBytes, err := hex.DecodeString(testData)
	require.NoError(t, err)

	type EmbeddedPointer struct {
		Data string `maxminddb:"data"`
	}

	target := &struct {
		*EmbeddedPointer

		Other string `maxminddb:"other"`
	}{}

	decoder := New(testBytes)
	err = decoder.Decode(0, target)
	require.NoError(t, err)

	// Test embedded pointer field access - this was causing nil pointer dereference before fix
	require.NotNil(t, target.EmbeddedPointer, "Embedded pointer should be initialized")
	assert.Equal(t, "test", target.Data)
}

// TestFieldCaching tests the field caching mechanism works with new precedence rules.
func TestFieldCaching(t *testing.T) {
	type Embedded struct {
		Field1 string `maxminddb:"field1"`
	}

	type TestStruct struct {
		Embedded

		Field2 int  `maxminddb:"field2"`
		Field3 bool `maxminddb:"field3"`
	}

	// Test that multiple instances use cached fields
	s1 := TestStruct{}
	s2 := TestStruct{}

	fields1 := cachedFields(reflect.ValueOf(s1))
	fields2 := cachedFields(reflect.ValueOf(s2))

	// Should be the same cached instance
	assert.Same(t, fields1, fields2, "Same struct type should use cached fields")

	// Verify field mapping includes embedded fields
	expectedFieldNames := []string{"field1", "field2", "field3"}

	assert.Len(t, fields1.namedFields, 3, "Should have 3 named fields")
	for _, name := range expectedFieldNames {
		assert.Contains(t, fields1.namedFields, name, "Should contain field: "+name)
		assert.NotNil(t, fields1.namedFields[name], "Field info should not be nil: "+name)
	}
}

func TestPointerStructFieldCaching(t *testing.T) {
	type inner struct {
		En string `maxminddb:"en"`
	}

	type outer struct {
		Inner *inner `maxminddb:"inner"`
	}

	fields := makeStructFields(reflect.TypeFor[outer]())
	require.Contains(t, fields.namedFields, "inner")
	require.NotNil(t, fields.namedFields["inner"].structFields)

	// Test data: {"inner": {"en": "Foo"}}
	testData := "e145696e6e6572e142656e43466f6f"
	testBytes, err := hex.DecodeString(testData)
	require.NoError(t, err)

	var target outer
	decoder := New(testBytes)
	require.NoError(t, decoder.Decode(0, &target))
	require.NotNil(t, target.Inner)
	assert.Equal(t, "Foo", target.Inner.En)
}

func TestNestedStructWrongKindUsesFieldOffset(t *testing.T) {
	type inner struct {
		Name string `maxminddb:"name"`
	}
	tests := map[string][]byte{
		"direct scalar": {0xe1, 0x46, 'n', 'e', 's', 't', 'e', 'd', 0x80},
		"pointer to scalar": {
			0xe1, 0x46, 'n', 'e', 's', 't', 'e', 'd',
			0x20, 0x0a, // pointer to the scalar at offset 10
			0x80,
		},
	}

	for name, data := range tests {
		t.Run(name+"/value", func(t *testing.T) {
			var target struct {
				Nested inner `maxminddb:"nested"`
			}
			decoder := New(data)
			err := decoder.Decode(0, &target)
			require.Error(t, err)
			require.ErrorContains(t, err, "cannot unmarshal")
			var typeError mmdberrors.UnmarshalTypeError
			require.ErrorAs(t, err, &typeError)
		})

		t.Run(name+"/pointer", func(t *testing.T) {
			var target struct {
				Nested *inner `maxminddb:"nested"`
			}
			decoder := New(data)
			err := decoder.Decode(0, &target)
			require.Error(t, err)
			require.ErrorContains(t, err, "cannot unmarshal")
			var typeError mmdberrors.UnmarshalTypeError
			require.ErrorAs(t, err, &typeError)
			require.Nil(t, target.Nested)
		})
	}
}

func TestRecursivePointerStructFieldCaching(t *testing.T) {
	type node struct {
		Next *node  `maxminddb:"next"`
		Name string `maxminddb:"name"`
	}

	fields := makeStructFields(reflect.TypeFor[node]())
	require.Contains(t, fields.namedFields, "next")
	assert.Nil(t, fields.namedFields["next"].structFields)
}

func TestPointerStructFieldCachingChecksDepth(t *testing.T) {
	type inner struct {
		En string `maxminddb:"en"`
	}

	fields := makeStructFields(reflect.TypeFor[inner]())
	tests := map[string][]byte{
		"direct map": {0xe0},
		"pointer": {
			0x20, 0x02,
			0xe0,
		},
	}

	for name, data := range tests {
		t.Run(name+"/value struct", func(t *testing.T) {
			decoder := New(data)
			var target inner
			_, ok, err := decoder.tryDecodeStructWithFields(
				0,
				addressableValue{Value: reflect.ValueOf(&target).Elem()},
				maximumDataStructureDepth,
				fields,
			)

			require.True(t, ok)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "exceeded maximum data structure depth")
		})

		t.Run(name+"/pointer struct", func(t *testing.T) {
			decoder := New(data)
			var target *inner
			_, ok, err := decoder.tryDecodePointerStructWithFields(
				0,
				addressableValue{Value: reflect.ValueOf(&target).Elem()},
				maximumDataStructureDepth,
				fields,
			)

			require.True(t, ok)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "exceeded maximum data structure depth")
			assert.Nil(t, target)
		})
	}
}

type taggedEmbeddedNames struct {
	En string `maxminddb:"en"`
}

// TestTaggedEmbeddedStructIsNamedField tests that an embedded struct with a
// name tag is only a named field, as in encoding/json. Its fields are not
// promoted to the parent.
func TestTaggedEmbeddedStructIsNamedField(t *testing.T) {
	// {"names": {"en": "X"}}
	nested, err := hex.DecodeString("e1456e616d6573e142656e4158")
	require.NoError(t, err)
	// {"en": "X"}
	flat, err := hex.DecodeString("e142656e4158")
	require.NoError(t, err)

	t.Run("struct", func(t *testing.T) {
		type record struct {
			taggedEmbeddedNames `maxminddb:"names"`
		}

		fields := makeStructFields(reflect.TypeFor[record]())
		assert.Contains(t, fields.namedFields, "names")
		assert.NotContains(t, fields.namedFields, "en")

		var got record
		d := New(nested)
		require.NoError(t, d.Decode(0, &got))
		assert.Equal(t, "X", got.En)

		got = record{}
		d = New(flat)
		require.NoError(t, d.Decode(0, &got))
		assert.Empty(t, got.En, "a parent key must not fill a field of a tagged embedded struct")
	})

	t.Run("pointer", func(t *testing.T) {
		type Names struct {
			En string `maxminddb:"en"`
		}
		type record struct {
			*Names `maxminddb:"names"`
		}

		var got record
		d := New(nested)
		require.NoError(t, d.Decode(0, &got))
		require.NotNil(t, got.Names)
		assert.Equal(t, "X", got.En)

		got = record{}
		d = New(flat)
		require.NoError(t, d.Decode(0, &got))
		assert.Nil(t, got.Names)
	})

	t.Run("exported", func(t *testing.T) {
		type Names struct {
			En string `maxminddb:"en"`
		}
		type record struct {
			Names `maxminddb:"names"`
		}

		var got record
		d := New(flat)
		require.NoError(t, d.Decode(0, &got))
		assert.Empty(t, got.En)

		d = New(nested)
		require.NoError(t, d.Decode(0, &got))
		assert.Equal(t, "X", got.En)
	})

	t.Run("same type embedded without a tag is still promoted", func(t *testing.T) {
		type Names struct {
			En string `maxminddb:"en"`
		}
		type Wrapper struct {
			Names
		}
		type record struct {
			Names `maxminddb:"names"`
			Wrapper
		}

		var got record
		d := New(flat)
		require.NoError(t, d.Decode(0, &got))
		assert.Equal(t, "X", got.Wrapper.En)
		assert.Empty(t, got.En, "the tagged Names must not get the parent-level key")
	})
}

type unexportedEmbeddedUnmarshalerA struct {
	V string
}

func (u *unexportedEmbeddedUnmarshalerA) UnmarshalMaxMindDB(d *Decoder) error {
	v, err := d.ReadString()
	u.V = v
	return err
}

type unexportedEmbeddedUnmarshalerB struct {
	V string
}

func (u *unexportedEmbeddedUnmarshalerB) UnmarshalMaxMindDB(d *Decoder) error {
	v, err := d.ReadString()
	u.V = v
	return err
}

type unexportedEmbeddedCursorUnmarshalerA struct {
	V string
}

func (u *unexportedEmbeddedCursorUnmarshalerA) UnmarshalMaxMindDBCursor(
	c Cursor,
) (Cursor, error) {
	v, next, err := c.ReadString()
	u.V = v
	return next, err
}

type unexportedEmbeddedCursorUnmarshalerB struct {
	V string
}

func (u *unexportedEmbeddedCursorUnmarshalerB) UnmarshalMaxMindDBCursor(
	c Cursor,
) (Cursor, error) {
	v, next, err := c.ReadString()
	u.V = v
	return next, err
}

// TestUnexportedTaggedEmbeddedUnmarshaler tests that decoding returns an error
// instead of panicking when a record has the key of a named field that is an
// unexported embedded struct with a custom unmarshaler. Each parent is a named
// type with two such fields. The two methods conflict, so neither is promoted
// to the parent, and reflection decodes the parent field by field.
func TestUnexportedTaggedEmbeddedUnmarshaler(t *testing.T) {
	// {"a": "x", "b": "z"}
	data, err := hex.DecodeString("e2416141784162417a")
	require.NoError(t, err)

	t.Run("used", func(t *testing.T) {
		type record struct {
			unexportedEmbeddedUnmarshalerA `maxminddb:"a"`
			unexportedEmbeddedUnmarshalerB `maxminddb:"b"`
		}

		var got record

		d := New(data)
		require.NotPanics(t, func() {
			err = d.Decode(0, &got)
		})
		require.EqualError(
			t,
			err,
			"at offset 0, path /a: cannot decode into unexported embedded field of type "+
				"decoder.unexportedEmbeddedUnmarshalerA: its type has a custom unmarshaler",
		)
	})

	t.Run("cursor unmarshaler", func(t *testing.T) {
		type record struct {
			unexportedEmbeddedCursorUnmarshalerA `maxminddb:"a"`
			unexportedEmbeddedCursorUnmarshalerB `maxminddb:"b"`
		}

		var got record

		d := New(data)
		require.NotPanics(t, func() {
			err = d.Decode(0, &got)
		})
		require.EqualError(
			t,
			err,
			"at offset 0, path /a: cannot decode into unexported embedded field of type "+
				"decoder.unexportedEmbeddedCursorUnmarshalerA: its type has a custom unmarshaler",
		)
	})

	t.Run("slice element and map value", func(t *testing.T) {
		type record struct {
			unexportedEmbeddedUnmarshalerA `maxminddb:"a"`
			unexportedEmbeddedUnmarshalerB `maxminddb:"b"`
		}
		const want = "cannot decode into unexported embedded field of type " +
			"decoder.unexportedEmbeddedUnmarshalerA: its type has a custom unmarshaler"

		// [{"a": "x", "b": "z"}]
		sliceData, err := hex.DecodeString("0104e2416141784162417a")
		require.NoError(t, err)
		var gotSlice []record
		d := New(sliceData)
		require.NotPanics(t, func() {
			err = d.Decode(0, &gotSlice)
		})
		require.ErrorContains(t, err, want)

		// {"k": {"a": "x", "b": "z"}}
		mapData, err := hex.DecodeString("e1416be2416141784162417a")
		require.NoError(t, err)
		var gotMap map[string]record
		d = New(mapData)
		require.NotPanics(t, func() {
			err = d.Decode(0, &gotMap)
		})
		require.ErrorContains(t, err, want)
	})

	t.Run("key not in record", func(t *testing.T) {
		// {"c": "y"}
		other, err := hex.DecodeString("e141634179")
		require.NoError(t, err)

		type record struct {
			unexportedEmbeddedUnmarshalerA `maxminddb:"a"`
			unexportedEmbeddedUnmarshalerB `maxminddb:"b"`

			C string `maxminddb:"c"`
		}

		var got record

		d := New(other)
		require.NoError(t, d.Decode(0, &got))
		assert.Equal(t, "y", got.C)
	})

	t.Run("shadowed", func(t *testing.T) {
		// The direct fields are shallower than the fields of Inner, so they
		// win for keys "a" and "b".
		type Inner struct {
			unexportedEmbeddedUnmarshalerA `maxminddb:"a"`
			unexportedEmbeddedUnmarshalerB `maxminddb:"b"`
		}
		type record struct {
			Inner

			A string `maxminddb:"a"`
			B string `maxminddb:"b"`
		}

		var got record

		d := New(data)
		require.NoError(t, d.Decode(0, &got))
		assert.Equal(t, "x", got.A)
		assert.Equal(t, "z", got.B)
	})
}

type unexportedEmbeddedUnmarshalerHolder struct {
	A unexportedEmbeddedUnmarshalerA `maxminddb:"a"`
}

// TestUnexportedTaggedEmbeddedStructWithUnmarshalerField tests that an
// unexported embedded struct with a name tag decodes when its own type has no
// custom unmarshaler but one of its exported fields does.
func TestUnexportedTaggedEmbeddedStructWithUnmarshalerField(t *testing.T) {
	// {"w": {"a": "x"}}
	data, err := hex.DecodeString("e14177e141614178")
	require.NoError(t, err)

	var got struct {
		unexportedEmbeddedUnmarshalerHolder `maxminddb:"w"`
	}
	d := New(data)
	require.NoError(t, d.Decode(0, &got))
	assert.Equal(t, "x", got.A.V)
}

type unexportedEmbeddedPointerTarget struct {
	S string `maxminddb:"s"`
}

type unexportedBigIntAlias = big.Int

type unexportedEmbeddedPointerInt int

type UnexportedEmbeddedPointerParent struct {
	*unexportedEmbeddedPointerTarget
}

// TestUnexportedEmbeddedPointer tests an embedded pointer to an unexported
// struct. Reflection cannot set such a pointer, so decoding returns an error
// when the pointer is nil and the record has a key for one of its fields.
func TestUnexportedEmbeddedPointer(t *testing.T) {
	// {"s": "x", "n": 5}
	data, err := hex.DecodeString("e241734178416ea105")
	require.NoError(t, err)
	// {"e": {"s": "x"}}
	taggedData, err := hex.DecodeString("e14165e141734178")
	require.NoError(t, err)

	type record struct {
		*unexportedEmbeddedPointerTarget

		N uint `maxminddb:"n"`
	}
	type taggedRecord struct {
		*unexportedEmbeddedPointerTarget `maxminddb:"e"`
	}

	t.Run("nil pointer with matching key", func(t *testing.T) {
		var got record
		d := New(data)
		require.EqualError(
			t,
			d.Decode(0, &got),
			"at offset 0, path /s: cannot set embedded pointer to unexported struct type "+
				"decoder.unexportedEmbeddedPointerTarget",
		)
	})

	t.Run("nil pointer without matching key", func(t *testing.T) {
		// {"n": 5}
		data, err := hex.DecodeString("e1416ea105")
		require.NoError(t, err)

		var got record
		d := New(data)
		require.NoError(t, d.Decode(0, &got))
		assert.Nil(t, got.unexportedEmbeddedPointerTarget)
		assert.Equal(t, uint(5), got.N)
	})

	t.Run("pointer set by the caller", func(t *testing.T) {
		got := record{unexportedEmbeddedPointerTarget: &unexportedEmbeddedPointerTarget{}}
		d := New(data)
		require.NoError(t, d.Decode(0, &got))
		assert.Equal(t, "x", got.S)
		assert.Equal(t, uint(5), got.N)
	})

	t.Run("nil pointer below an exported embedded pointer", func(t *testing.T) {
		var got struct {
			*UnexportedEmbeddedPointerParent
		}
		d := New(data)
		require.EqualError(
			t,
			d.Decode(0, &got),
			"at offset 0, path /s: cannot set embedded pointer to unexported struct type "+
				"decoder.unexportedEmbeddedPointerTarget",
		)
		// As in encoding/json/v2, the exported pointer above the failed
		// one stays allocated.
		assert.NotNil(t, got.UnexportedEmbeddedPointerParent)
	})

	t.Run("nil pointer below an embedded struct value", func(t *testing.T) {
		var got struct {
			UnexportedEmbeddedPointerParent
		}
		d := New(data)
		require.EqualError(
			t,
			d.Decode(0, &got),
			"at offset 0, path /s: cannot set embedded pointer to unexported struct type "+
				"decoder.unexportedEmbeddedPointerTarget",
		)
	})

	// This is existing behavior, kept on purpose. encoding/json/v2 rejects
	// this type. The decoder drops the value.
	t.Run("pointer to an unexported type that is not a struct", func(t *testing.T) {
		var got struct {
			*unexportedEmbeddedPointerInt `maxminddb:"s"`

			N uint `maxminddb:"n"`
		}
		d := New(data)
		require.NoError(t, d.Decode(0, &got))
		assert.Nil(t, got.unexportedEmbeddedPointerInt)
		assert.Equal(t, uint(5), got.N)
	})

	t.Run("nil pointer shadows a later embedded struct", func(t *testing.T) {
		type Other struct {
			S string `maxminddb:"s"`
		}
		var got struct {
			*unexportedEmbeddedPointerTarget
			Other
		}
		d := New(data)
		require.EqualError(
			t,
			d.Decode(0, &got),
			"at offset 0, path /s: cannot set embedded pointer to unexported struct type "+
				"decoder.unexportedEmbeddedPointerTarget",
		)
	})

	t.Run("nil pointer with name tag", func(t *testing.T) {
		var got taggedRecord
		var err error
		d := New(taggedData)
		require.NotPanics(t, func() {
			err = d.Decode(0, &got)
		})
		require.EqualError(
			t,
			err,
			"at offset 0, path /e: cannot set embedded pointer to unexported struct type "+
				"decoder.unexportedEmbeddedPointerTarget",
		)
	})

	t.Run("pointer with name tag to a custom unmarshaler", func(t *testing.T) {
		// {"a": "x", "b": "z"}
		data, err := hex.DecodeString("e2416141784162417a")
		require.NoError(t, err)

		// The two methods conflict, so neither is promoted to the parent.
		got := struct {
			*unexportedEmbeddedUnmarshalerA `maxminddb:"a"`
			*unexportedEmbeddedUnmarshalerB `maxminddb:"b"`
		}{&unexportedEmbeddedUnmarshalerA{}, &unexportedEmbeddedUnmarshalerB{}}
		d := New(data)
		require.NotPanics(t, func() {
			err = d.Decode(0, &got)
		})
		require.EqualError(
			t,
			err,
			"at offset 0, path /a: cannot decode into unexported embedded field of type "+
				"decoder.unexportedEmbeddedUnmarshalerA: its type has a custom unmarshaler",
		)
	})

	t.Run("pointer with name tag to a big.Int alias", func(t *testing.T) {
		// {"u": uint128(5)}
		data, err := hex.DecodeString("e14175010305")
		require.NoError(t, err)

		got := struct {
			*unexportedBigIntAlias `maxminddb:"u"`
		}{big.NewInt(7)}
		d := New(data)
		require.NotPanics(t, func() {
			err = d.Decode(0, &got)
		})
		require.EqualError(
			t,
			err,
			"at offset 0, path /u: cannot set unexported embedded field of type big.Int",
		)
		assert.Equal(t, int64(7), got.Int64())
	})

	t.Run("big.Int alias value with name tag", func(t *testing.T) {
		// {"u": uint128(5)}
		data, err := hex.DecodeString("e14175010305")
		require.NoError(t, err)

		var got struct {
			unexportedBigIntAlias `maxminddb:"u"`
		}
		d := New(data)
		require.NotPanics(t, func() {
			err = d.Decode(0, &got)
		})
		require.EqualError(
			t,
			err,
			"at offset 0, path /u: cannot set unexported embedded field of type big.Int",
		)
	})

	t.Run("pointer with name tag set by the caller", func(t *testing.T) {
		got := taggedRecord{unexportedEmbeddedPointerTarget: &unexportedEmbeddedPointerTarget{}}
		d := New(taggedData)
		require.NoError(t, d.Decode(0, &got))
		assert.Equal(t, "x", got.S)
	})
}

func TestEmbeddedPointerResetOnFieldError(t *testing.T) {
	type Embedded struct {
		First  uint32 `maxminddb:"first"`
		Second uint32 `maxminddb:"second"`
	}
	type Record struct {
		*Embedded
	}

	// {first: "x"}. A string does not decode into uint32.
	firstFails := []byte{0xe1, 0x45, 'f', 'i', 'r', 's', 't', 0x41, 'x'}

	var got Record
	d := New(firstFails)
	require.Error(t, d.Decode(0, &got))
	require.Nil(t, got.Embedded, "a failed field decode must not leave a new embedded pointer")

	// {first: 7, second: "x"}. The first field keeps the pointer that it set.
	got = Record{}
	d = New([]byte{
		0xe2,
		0x45, 'f', 'i', 'r', 's', 't', 0xc1, 7,
		0x46, 's', 'e', 'c', 'o', 'n', 'd', 0x41, 'x',
	})
	require.Error(t, d.Decode(0, &got))
	require.NotNil(t, got.Embedded)
	require.Equal(t, uint32(7), got.First)

	// A pointer that the caller set stays.
	existing := &Embedded{Second: 3}
	got = Record{Embedded: existing}
	d = New(firstFails)
	require.Error(t, d.Decode(0, &got))
	require.Same(t, existing, got.Embedded)

	// With 2 levels, the decoder resets the outermost pointer that it set.
	type Outer struct {
		*Embedded
	}
	type Deep struct {
		*Outer
	}
	var deep Deep
	d = New(firstFails)
	require.Error(t, d.Decode(0, &deep))
	require.Nil(t, deep.Outer)

	outer := &Outer{}
	deep = Deep{Outer: outer}
	d = New(firstFails)
	require.Error(t, d.Decode(0, &deep))
	require.Same(t, outer, deep.Outer)
	require.Nil(t, outer.Embedded)

	// The error for a nil embedded pointer to an unexported struct keeps the
	// exported pointer above it, with or without a name tag on the embed.
	type TaggedParent struct {
		*unexportedEmbeddedPointerTarget `maxminddb:"e"`
	}
	var tagged struct {
		*TaggedParent
	}
	// {e: {s: "x"}}
	d = New([]byte{0xe1, 0x41, 'e', 0xe1, 0x41, 's', 0x41, 'x'})
	require.EqualError(
		t,
		d.Decode(0, &tagged),
		"at offset 0, path /e: cannot set embedded pointer to unexported struct type "+
			"decoder.unexportedEmbeddedPointerTarget",
	)
	require.NotNil(t, tagged.TaggedParent)

	var promoted struct {
		*UnexportedEmbeddedPointerParent
	}
	// {s: "x"}
	d = New([]byte{0xe1, 0x41, 's', 0x41, 'x'})
	require.Error(t, d.Decode(0, &promoted))
	require.NotNil(t, promoted.UnexportedEmbeddedPointerParent)
}

// TestUnexportedEmbeddedPointerKeepsPointersAbove tests the error for a nil
// embedded pointer to an unexported struct. Every pointer that the decoder
// allocated above that pointer stays set. So do the fields that the decoder
// set before the error.
func TestUnexportedEmbeddedPointerKeepsPointersAbove(t *testing.T) {
	type Parent struct {
		*unexportedEmbeddedPointerTarget

		First string `maxminddb:"first"`
	}
	const wantErr = "at offset 0, path /outer/s: cannot set embedded pointer to " +
		"unexported struct type decoder.unexportedEmbeddedPointerTarget"
	// {outer: {first: "a", s: "x"}}
	nested := []byte{
		0xe1, 0x45, 'o', 'u', 't', 'e', 'r',
		0xe2, 0x45, 'f', 'i', 'r', 's', 't', 0x41, 'a', 0x41, 's', 0x41, 'x',
	}

	t.Run("embedded pointer with name tag", func(t *testing.T) {
		var got struct {
			*Parent `maxminddb:"outer"`
		}
		d := New(nested)
		require.EqualError(t, d.Decode(0, &got), wantErr)
		require.NotNil(t, got.Parent)
		require.Equal(t, "a", got.First)
	})

	t.Run("named pointer field", func(t *testing.T) {
		var got struct {
			Outer **Parent `maxminddb:"outer"`
		}
		d := New(nested)
		require.EqualError(t, d.Decode(0, &got), wantErr)
		require.NotNil(t, got.Outer)
		require.NotNil(t, *got.Outer)
		require.Equal(t, "a", (*got.Outer).First)
	})

	// {outer: {k: {first: "a", s: "x"}}}
	inMap := append([]byte{0xe1, 0x45, 'o', 'u', 't', 'e', 'r', 0xe1, 0x41, 'k'}, nested[7:]...)
	const wantMapErr = "at offset 0, path /outer/k/s: cannot set embedded pointer to " +
		"unexported struct type decoder.unexportedEmbeddedPointerTarget"

	t.Run("pointer to map of pointers", func(t *testing.T) {
		var got struct {
			Outer *map[string]*Parent `maxminddb:"outer"`
		}
		d := New(inMap)
		require.EqualError(t, d.Decode(0, &got), wantMapErr)
		require.NotNil(t, got.Outer)
		require.Contains(t, *got.Outer, "k")
		require.NotNil(t, (*got.Outer)["k"])
		require.Equal(t, "a", (*got.Outer)["k"].First)
	})

	t.Run("existing map entry stays", func(t *testing.T) {
		existing := &Parent{First: "saved"}
		got := struct {
			Outer map[string]*Parent `maxminddb:"outer"`
		}{Outer: map[string]*Parent{"k": existing}}
		d := New(inMap)
		require.EqualError(t, d.Decode(0, &got), wantMapErr)
		require.Same(t, existing, got.Outer["k"])
		require.Equal(t, "saved", existing.First)
	})

	t.Run("key that cannot be hashed gets no entry", func(t *testing.T) {
		var got struct {
			Outer map[unhashableMapKey]*Parent `maxminddb:"outer"`
		}
		d := New(inMap)
		require.EqualError(t, d.Decode(0, &got), wantMapErr)
		require.Empty(t, got.Outer)
	})

	t.Run("other value error adds no entry", func(t *testing.T) {
		// {a: {first: "a"}, b: "x"}
		data := []byte{
			0xe2, 0x41, 'a', 0xe1, 0x45, 'f', 'i', 'r', 's', 't', 0x41, 'a',
			0x41, 'b', 0x41, 'x',
		}
		var got map[string]*Parent
		d := New(data)
		var typeErr mmdberrors.UnmarshalTypeError
		require.ErrorAs(t, d.Decode(0, &got), &typeErr)
		require.Contains(t, got, "a")
		require.NotContains(t, got, "b")
	})

	t.Run("custom unmarshaler keeps its pointer", func(t *testing.T) {
		var inStruct struct {
			Outer *failingEmbeddedPointerUnmarshaler `maxminddb:"outer"`
		}
		d := New(nested)
		require.EqualError(t, d.Decode(0, &inStruct), wantErr)
		require.NotNil(t, inStruct.Outer)
		require.True(t, inStruct.Outer.Called)

		var inMapValue struct {
			Outer map[string]*failingEmbeddedPointerUnmarshaler `maxminddb:"outer"`
		}
		d = New(inMap)
		require.EqualError(t, d.Decode(0, &inMapValue), wantMapErr)
		require.NotNil(t, inMapValue.Outer["k"])
		require.True(t, inMapValue.Outer["k"].Called)
	})

	t.Run("slice of pointers", func(t *testing.T) {
		var got struct {
			Outer []*Parent `maxminddb:"outer"`
		}
		// {outer: [{first: "a", s: "x"}]}
		d := New(append([]byte{0xe1, 0x45, 'o', 'u', 't', 'e', 'r', 0x01, 0x04}, nested[7:]...))
		require.Error(t, d.Decode(0, &got))
		require.Len(t, got.Outer, 1)
		require.NotNil(t, got.Outer[0])
		require.Equal(t, "a", got.Outer[0].First)
	})

	t.Run("embedded pointer above a named field", func(t *testing.T) {
		type Mid struct {
			Child *UnexportedEmbeddedPointerParent `maxminddb:"child"`
		}
		var got struct {
			*Mid
		}
		// {child: {s: "x"}}
		d := New([]byte{0xe1, 0x45, 'c', 'h', 'i', 'l', 'd', 0xe1, 0x41, 's', 0x41, 'x'})
		require.Error(t, d.Decode(0, &got))
		require.NotNil(t, got.Mid)
		require.NotNil(t, got.Child)
	})
}

// failingEmbeddedPointerUnmarshaler records the call and returns the error
// of a reflective decode that reaches an unsettable embedded pointer.
type failingEmbeddedPointerUnmarshaler struct {
	Called bool
}

func (u *failingEmbeddedPointerUnmarshaler) UnmarshalMaxMindDB(*Decoder) error {
	u.Called = true
	// {"s": "x"}
	var parent UnexportedEmbeddedPointerParent
	d := New([]byte{0xe1, 0x41, 's', 0x41, 'x'})
	return d.Decode(0, &parent)
}

// unhashableMapKey is a map key that its unmarshaler fills with a slice. Go
// accepts the type as a key, but a lookup of such a value panics.
type unhashableMapKey struct {
	Value any
}

func (key *unhashableMapKey) UnmarshalMaxMindDB(d *Decoder) error {
	_, err := d.ReadString()
	key.Value = []int{1}
	return err
}
