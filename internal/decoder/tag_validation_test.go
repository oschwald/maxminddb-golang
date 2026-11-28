package decoder

import (
	"reflect"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseFieldTag(t *testing.T) {
	tests := []struct {
		name        string
		fieldName   string
		tag         string
		expectError bool
		description string
	}{
		{
			name:        "ValidTag",
			fieldName:   "TestField",
			tag:         "valid_field",
			expectError: false,
			description: "Valid tag should not error",
		},
		{
			name:        "IgnoreTag",
			fieldName:   "TestField",
			tag:         "-",
			expectError: false,
			description: "Ignore tag should not error",
		},
		{
			name:        "EmptyTag",
			fieldName:   "TestField",
			tag:         "",
			expectError: false,
			description: "Empty tag should not error",
		},
		{
			name:        "ComplexValidTag",
			fieldName:   "TestField",
			tag:         "some_complex_field_name_123",
			expectError: false,
			description: "Complex valid tag should not error",
		},
		{
			name:        "InvalidUTF8",
			fieldName:   "TestField",
			tag:         "field\xff\xfe",
			expectError: true,
			description: "Invalid UTF-8 should error",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Create a mock struct field
			field := reflect.StructField{
				Name: tt.fieldName,
				Type: reflect.TypeFor[string](),
			}

			_, err := parseFieldTag(field, tt.tag)

			if tt.expectError {
				require.Error(t, err, tt.description)
				assert.EqualError(
					t,
					err,
					`invalid maxminddb struct tag on field "`+tt.fieldName+`": must be valid UTF-8`,
				)
			} else {
				assert.NoError(t, err, tt.description)
			}
		})
	}
}

// TestTagValidationIntegration tests that tag validation works during field processing.
func TestTagValidationIntegration(t *testing.T) {
	// Test that makeStructFields processes tags without panicking
	// even when there are validation errors

	type TestStruct struct {
		ValidField   string `maxminddb:"valid"`
		IgnoredField string `maxminddb:"-"`
		NoTagField   string
	}

	// This should not panic even with invalid tags
	structType := reflect.TypeFor[TestStruct]()
	fields := makeStructFields(structType)

	// Verify that valid fields are still processed
	assert.Contains(t, fields.namedFields, "valid", "Valid field should be processed")
	assert.Contains(t, fields.namedFields, "NoTagField", "Field without tag should use field name")

	// The important thing is that it doesn't crash
	assert.NotNil(t, fields.namedFields, "Fields map should be created")
}

func TestDecodeReturnsErrorOnInvalidStructTag(t *testing.T) {
	invalidTag := string([]byte{
		'm', 'a', 'x', 'm', 'i', 'n', 'd', 'd', 'b', ':', '"',
		'b', 'a', 'd', 0xff,
		'"',
	})

	structType := reflect.StructOf([]reflect.StructField{{
		Name: "Field",
		Type: reflect.TypeFor[string](),
		Tag:  reflect.StructTag(invalidTag),
	}})

	value := reflect.New(structType).Interface()
	d := New([]byte{0xe0}) // empty map
	err := d.Decode(0, value)

	require.Error(t, err)
	assert.ErrorContains(
		t,
		err,
		`invalid maxminddb struct tag on field "Field": must be valid UTF-8`,
	)
}

func TestDecodeReturnsErrorOnMalformedRawStructTag(t *testing.T) {
	tests := []struct {
		name    string
		tag     string
		wantErr string
	}{
		{
			name:    "unterminated value",
			tag:     `maxminddb:"name`,
			wantErr: `invalid maxminddb struct tag on field "Field": unterminated value`,
		},
		{
			name:    "missing colon",
			tag:     `maxminddb"name"`,
			wantErr: `invalid maxminddb struct tag on field "Field": missing quoted value`,
		},
		{
			name:    "invalid UTF-8 after escaped quote",
			tag:     "maxminddb:\"a\\\"\xff\"",
			wantErr: `invalid maxminddb struct tag on field "Field": must be valid UTF-8`,
		},
		{
			name:    "invalid UTF-8 from escape",
			tag:     `maxminddb:"\xff"`,
			wantErr: `invalid maxminddb struct tag on field "Field": must be valid UTF-8`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.ErrorContains(t, decodeEmptyMapWithTag(tt.tag), tt.wantErr)
		})
	}
}

func TestDecodeIgnoresInvalidUTF8InOtherTagKey(t *testing.T) {
	// The key "xmaxminddb" contains the text `maxminddb:"`.
	require.NoError(t, decodeEmptyMapWithTag("xmaxminddb:\"\xff\""))
}

func decodeEmptyMapWithTag(tag string) error {
	structType := reflect.StructOf([]reflect.StructField{{
		Name: "Field",
		Type: reflect.TypeFor[string](),
		Tag:  reflect.StructTag(tag),
	}})

	d := New([]byte{0xe0}) // empty map
	return d.Decode(0, reflect.New(structType).Interface())
}
