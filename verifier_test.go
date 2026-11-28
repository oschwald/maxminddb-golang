package maxminddb

import (
	"bytes"
	"encoding/hex"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var verifiedOffsetsSink map[uint]struct{}

func BenchmarkVerify(b *testing.B) {
	for _, name := range []string{"GeoIP2-City-Test.mmdb", "GeoIP2-Country-Test.mmdb"} {
		b.Run(name, func(b *testing.B) {
			reader, err := Open(testFile(name))
			require.NoError(b, err)
			b.Cleanup(func() { require.NoError(b, reader.Close()) })
			b.ReportAllocs()
			for b.Loop() {
				if err := reader.Verify(); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func amplifyingSearchTree(nodeCount uint) []byte {
	buffer := make([]byte, 0, int(nodeCount*6))
	appendPointer := func(pointer uint) {
		buffer = append(buffer, byte(pointer>>16), byte(pointer>>8), byte(pointer))
	}
	for node := range nodeCount {
		child := node + 1
		if child == nodeCount {
			child += dataSectionSeparatorSize
		}
		appendPointer(child)
		appendPointer(child)
	}
	return buffer
}

func BenchmarkVerifySearchTree(b *testing.B) {
	reader, err := Open(testFile("GeoIP2-Country-Test.mmdb"))
	require.NoError(b, err)
	b.Cleanup(func() { require.NoError(b, reader.Close()) })
	v := verifier{reader: reader}

	b.ReportAllocs()
	for b.Loop() {
		verifiedOffsetsSink, err = v.verifySearchTree()
		if err != nil {
			b.Fatal(err)
		}
	}
}

func TestVerifySearchTreeBoundsDAGTraversal(t *testing.T) {
	const nodeCount uint = 32

	v := verifier{reader: &Reader{
		buffer:          amplifyingSearchTree(nodeCount),
		dataSectionSize: 1,
		nodeOffsetMult:  6,
		Metadata: Metadata{
			IPVersion:  4,
			NodeCount:  nodeCount,
			RecordSize: 24,
		},
	}}
	offsets, stateCount, err := v.verifySearchTreeWithStateCount()
	require.NoError(t, err)
	assert.Equal(t, map[uint]struct{}{0: {}}, offsets)
	assert.Equal(t, nodeCount, stateCount)
}

func TestVerifySearchTreeRejectsCycleWithinStateBound(t *testing.T) {
	v := verifier{reader: &Reader{
		buffer:          make([]byte, 6),
		dataSectionSize: 1,
		nodeOffsetMult:  6,
		Metadata: Metadata{
			IPVersion:  4,
			NodeCount:  1,
			RecordSize: 24,
		},
	}}
	_, stateCount, err := v.verifySearchTreeWithStateCount()
	require.ErrorContains(t, err, "cycle")
	assert.Equal(t, uint(1), stateCount)
}

func TestVerifySearchTreeRejectsOverlongPathWithinStateBound(t *testing.T) {
	const nodeCount uint = 33

	v := verifier{reader: &Reader{
		buffer:          amplifyingSearchTree(nodeCount),
		dataSectionSize: 1,
		nodeOffsetMult:  6,
		Metadata: Metadata{
			IPVersion:  4,
			NodeCount:  nodeCount,
			RecordSize: 24,
		},
	}}
	_, stateCount, err := v.verifySearchTreeWithStateCount()
	require.ErrorContains(t, err, "bit depth 128")
	assert.Equal(t, uint(32), stateCount)
}

func TestVerifySearchTreeChecksMemoizedSubtreeHeight(t *testing.T) {
	tests := []struct {
		name      string
		ipVersion uint
		nodeCount uint
		wantError bool
	}{
		{name: "IPv4 at depth limit", ipVersion: 4, nodeCount: 32},
		{name: "IPv4 beyond depth limit", ipVersion: 4, nodeCount: 33, wantError: true},
		{name: "IPv6 at depth limit", ipVersion: 6, nodeCount: 128},
		{name: "IPv6 beyond depth limit", ipVersion: 6, nodeCount: 129, wantError: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			buffer := amplifyingSearchTree(test.nodeCount)
			setChildren := func(node, left, right uint) {
				for i, pointer := range [2]uint{left, right} {
					offset := node*6 + uint(i)*3
					buffer[offset] = byte(pointer >> 16)
					buffer[offset+1] = byte(pointer >> 8)
					buffer[offset+2] = byte(pointer)
				}
			}
			// The left branch first caches the height of the two-node subtree
			// 1 -> 2 -> data. The right branch takes a longer chain back to node
			// 1, which is still within the address depth limit. Its cached height
			// must count toward the full path, even without revisiting node 2.
			setChildren(0, 1, 3)
			dataPointer := test.nodeCount + dataSectionSeparatorSize
			setChildren(2, dataPointer, dataPointer)
			setChildren(test.nodeCount-1, 1, 1)

			v := verifier{reader: &Reader{
				buffer:          buffer,
				dataSectionSize: 1,
				nodeOffsetMult:  6,
				Metadata: Metadata{
					IPVersion:  test.ipVersion,
					NodeCount:  test.nodeCount,
					RecordSize: 24,
				},
			}}
			offsets, stateCount, err := v.verifySearchTreeWithStateCount()
			if test.wantError {
				require.ErrorContains(t, err, "path exceeds 128 bits")
			} else {
				require.NoError(t, err)
				assert.Equal(t, map[uint]struct{}{0: {}}, offsets)
			}
			assert.Equal(t, test.nodeCount, stateCount)
		})
	}
}

func TestVerifyRejectsInvalidPointerInUnknownMetadataField(t *testing.T) {
	data, err := os.ReadFile(testFile("MaxMind-DB-test-ipv4-24.mmdb"))
	require.NoError(t, err)

	markerOffset := bytes.LastIndex(data, metadataStartMarker)
	require.NotEqual(t, -1, markerOffset)
	metadataOffset := markerOffset + len(metadataStartMarker)
	require.Equal(t, byte(0xE9), data[metadataOffset])
	data[metadataOffset] = 0xEA
	data = append(data, 0x47)
	data = append(data, "unknown"...)
	data = append(data, 0x27, 0xFF)

	reader, err := OpenBytes(data)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, reader.Close()) })
	require.Error(t, reader.Verify())
}

func TestVerifyRejectsOverwrittenMetadataString(t *testing.T) {
	data, err := os.ReadFile(testFile("MaxMind-DB-test-ipv4-24.mmdb"))
	require.NoError(t, err)
	markerOffset := bytes.LastIndex(data, metadataStartMarker)
	require.NotEqual(t, -1, markerOffset)
	metadataOffset := markerOffset + len(metadataStartMarker)
	require.Equal(t, byte(0xe9), data[metadataOffset])
	data[metadataOffset] = 0xea
	data = append(data, 0x47)
	data = append(data, "unknown"...)
	data = append(data, 0xe2, 0x41, 'a', 0x41, 0xff, 0x41, 'a', 0x41, 'x')

	reader, err := OpenBytes(data)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, reader.Close()) })
	require.ErrorContains(t, reader.Verify(), "invalid UTF-8")
}

func TestVerifyMetadataPointersAfterRoot(t *testing.T) {
	tests := []struct {
		name    string
		value   []byte
		wantErr string
	}{
		{name: "valid string", value: []byte{0x42, 'o', 'k'}},
		{name: "invalid string", value: []byte{0x41, 0xff}, wantErr: "invalid UTF-8"},
		{name: "invalid map key", value: []byte{0xe1, 0x41, 0xff, 0xe0}, wantErr: "invalid UTF-8"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			data, err := os.ReadFile(testFile("MaxMind-DB-test-ipv4-24.mmdb"))
			require.NoError(t, err)
			markerOffset := bytes.LastIndex(data, metadataStartMarker)
			require.NotEqual(t, -1, markerOffset)
			metadataOffset := markerOffset + len(metadataStartMarker)
			require.Equal(t, byte(0xe9), data[metadataOffset])
			data[metadataOffset] = 0xea
			data = append(data, 0x47)
			data = append(data, "unknown"...)
			// Point to a value stored immediately after the metadata map.
			target := len(data) - metadataOffset + 2
			require.Less(t, target, 2048)
			data = append(data, 0x20|byte(target>>8), byte(target))
			data = append(data, tt.value...)

			reader, err := OpenBytes(data)
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, reader.Close()) })
			err = reader.Verify()
			if tt.wantErr == "" {
				require.NoError(t, err)
			} else {
				require.ErrorContains(t, err, tt.wantErr)
			}
		})
	}
}

// TestVerifyAcceptsNestedRecordTarget uses the database from GitHub #250. It
// has one 24-bit node. The left record points to {"a":{"b":"c"}} at data
// offset 0. The right record points to the nested {"b":"c"} at offset 3.
func TestVerifyAcceptsNestedRecordTarget(t *testing.T) {
	data, err := hex.DecodeString(
		"00001100001400000000000000000000000000000000e14161e141624163abcdef4d" +
			"61784d696e642e636f6de84a6e6f64655f636f756e74c1014b7265636f72645f73" +
			"697a65a1184a69705f76657273696f6ea1044d64617461626173655f74797065" +
			"524e65737465642d76616c75652d726570726f5b62696e6172795f666f726d6174" +
			"5f6d616a6f725f76657273696f6ea1025b62696e6172795f666f726d61745f6d69" +
			"6e6f725f76657273696f6ea04b6275696c645f65706f636801027b4b6465736372" +
			"697074696f6ee142656e4c4e65737465642076616c7565",
	)
	require.NoError(t, err)
	reader, err := OpenBytes(data)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, reader.Close()) })

	for _, tt := range []struct {
		ip     string
		offset uintptr
		value  any
	}{
		{ip: "0.0.0.0", offset: 0, value: map[string]any{"a": map[string]any{"b": "c"}}},
		{ip: "128.0.0.0", offset: 3, value: map[string]any{"b": "c"}},
	} {
		result := reader.Lookup(netip.MustParseAddr(tt.ip))
		require.NoError(t, result.Err())
		assert.Equal(t, tt.offset, result.Offset(), tt.ip)
		var value any
		require.NoError(t, result.Decode(&value))
		assert.Equal(t, tt.value, value, tt.ip)
	}

	require.NoError(t, reader.Verify())
}

// TestVerifyRejectsValueOnlyDataPointerReaches uses a database with one
// 24-bit node. Both records point to {"a": pointer to 0} at data offset 2.
// Only the data pointer reaches "x" at offset 0. The specification allows
// this and Lookup decodes it, but Verify rejects it.
func TestVerifyRejectsValueOnlyDataPointerReaches(t *testing.T) {
	data, err := hex.DecodeString(
		"000013000013000000000000000000000000000000004178e141612000abcdef4d61" +
			"784d696e642e636f6de84a6e6f64655f636f756e74c1014b7265636f72645f7369" +
			"7a65a1184a69705f76657273696f6ea1044d64617461626173655f74797065524e" +
			"65737465642d76616c75652d726570726f5b62696e6172795f666f726d61745f6d" +
			"616a6f725f76657273696f6ea1025b62696e6172795f666f726d61745f6d696e6f" +
			"725f76657273696f6ea04b6275696c645f65706f636801027b4b64657363726970" +
			"74696f6ee142656e4c4e65737465642076616c7565",
	)
	require.NoError(t, err)
	reader, err := OpenBytes(data)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, reader.Close()) })

	var value any
	require.NoError(t, reader.Lookup(netip.MustParseAddr("1.2.3.4")).Decode(&value))
	assert.Equal(t, map[string]any{"a": "x"}, value)

	require.ErrorContains(t, reader.Verify(), "that the search tree does not point to")
}

func TestVerifyOnTestDatabases(t *testing.T) {
	// Every database in testdata/test-data must pass Verify except the ones
	// below, whose error must still contain the listed text. A new upstream
	// fixture that fails must be listed here or fixed, and a listed fixture
	// that starts to pass, returns an error without that text or disappears
	// upstream fails the test, so the lists stay current.

	// These must be present and pass Verify.
	required := []string{
		"GeoIP2-Anonymous-IP-Test.mmdb",
		"GeoIP2-City-Test.mmdb",
		"GeoIP2-Connection-Type-Test.mmdb",
		"GeoIP2-Country-Test.mmdb",
		"GeoIP2-Domain-Test.mmdb",
		"GeoIP2-Enterprise-Test.mmdb",
		"GeoIP2-ISP-Test.mmdb",
		"MaxMind-DB-no-ipv4-search-tree.mmdb",
		"MaxMind-DB-string-value-entries.mmdb",
		"MaxMind-DB-test-decoder.mmdb",
		"MaxMind-DB-test-ipv4-24.mmdb",
		"MaxMind-DB-test-ipv4-28.mmdb",
		"MaxMind-DB-test-ipv4-32.mmdb",
		"MaxMind-DB-test-ipv6-24.mmdb",
		"MaxMind-DB-test-ipv6-28.mmdb",
		"MaxMind-DB-test-ipv6-32.mmdb",
		"MaxMind-DB-test-metadata-pointers.mmdb",
		"MaxMind-DB-test-mixed-24.mmdb",
		"MaxMind-DB-test-mixed-28.mmdb",
		"MaxMind-DB-test-mixed-32.mmdb",
		"MaxMind-DB-test-nested.mmdb",
	}

	// These fail in Open.
	failOpen := map[string]string{
		"GeoIP2-City-Test-Invalid-Node-Count.mmdb":    "invalid metadata",
		"MaxMind-DB-test-metadata-payload-limit.mmdb": "maximum decoded record size",
	}

	// These open but fail Verify. The decoder limit, payload amplification
	// and pointer DoS fixtures have an empty description map, which
	// verifyMetadata rejects before it reaches their data.
	const emptyDescription = "description - Expected: non-empty map"
	failVerify := map[string]string{
		"GeoIP2-City-Test-Broken-Double-Format.mmdb":                "(float 64 size of 5)",
		"MaxMind-DB-test-broken-pointers-24.mmdb":                   "search tree is corrupt",
		"MaxMind-DB-test-broken-search-tree-24.mmdb":                "cycle at node 0",
		"MaxMind-DB-test-decode-path-shared-budget.mmdb":            emptyDescription,
		"MaxMind-DB-test-decoder-payload-limit-over.mmdb":           emptyDescription,
		"MaxMind-DB-test-decoder-payload-limit.mmdb":                emptyDescription,
		"MaxMind-DB-test-decoder-value-limit-over.mmdb":             emptyDescription,
		"MaxMind-DB-test-decoder-value-limit-pointer-heavy.mmdb":    emptyDescription,
		"MaxMind-DB-test-decoder-value-limit.mmdb":                  emptyDescription,
		"MaxMind-DB-test-payload-amplification-dos-string.mmdb":     emptyDescription,
		"MaxMind-DB-test-payload-amplification-dos-worst-case.mmdb": emptyDescription,
		"MaxMind-DB-test-payload-amplification-dos.mmdb":            emptyDescription,
		"MaxMind-DB-test-pointer-decoder-dos-ipv6.mmdb":             emptyDescription,
		"MaxMind-DB-test-pointer-decoder-dos.mmdb":                  emptyDescription,
	}

	for _, database := range required {
		require.NotContains(t, failOpen, database)
		require.NotContains(t, failVerify, database)
	}
	for database := range failOpen {
		require.NotContains(t, failVerify, database)
	}

	entries, err := os.ReadDir(testFile(""))
	require.NoError(t, err)

	seen := map[string]bool{}
	for _, entry := range entries {
		database := entry.Name()
		if entry.IsDir() || filepath.Ext(database) != ".mmdb" {
			continue
		}
		seen[database] = true

		t.Run(database, func(t *testing.T) {
			reader, err := Open(testFile(database))
			if want, ok := failOpen[database]; ok {
				if err == nil {
					_ = reader.Close()
				}
				require.ErrorContains(t, err, want)
				return
			}
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, reader.Close()) })

			if want, ok := failVerify[database]; ok {
				require.ErrorContains(t, reader.Verify(), want)
				return
			}
			require.NoError(t, reader.Verify())
		})
	}

	for _, database := range required {
		assert.True(t, seen[database], "%v is not in testdata/test-data", database)
	}
	for _, list := range []map[string]string{failOpen, failVerify} {
		for database := range list {
			assert.True(t, seen[database], "%v is not in testdata/test-data", database)
		}
	}
}

func TestVerifyMetadataRejectsInvalidUTF8(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*Metadata)
		errMsg string
	}{
		{
			name: "database type",
			mutate: func(metadata *Metadata) {
				metadata.DatabaseType = "Test\xff"
			},
			errMsg: "database_type contains invalid UTF-8",
		},
		{
			name: "description key",
			mutate: func(metadata *Metadata) {
				metadata.Description = map[string]string{"\xff": "test"}
			},
			errMsg: "description contains invalid UTF-8",
		},
		{
			name: "description value",
			mutate: func(metadata *Metadata) {
				metadata.Description = map[string]string{"en": "test\xff"}
			},
			errMsg: "description contains invalid UTF-8",
		},
		{
			name: "languages",
			mutate: func(metadata *Metadata) {
				metadata.Languages = []string{"en\xff"}
			},
			errMsg: "languages contains invalid UTF-8",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			metadata := Metadata{
				Description:              map[string]string{"en": "test"},
				DatabaseType:             "Test",
				BinaryFormatMajorVersion: 2,
				BinaryFormatMinorVersion: 0,
				IPVersion:                4,
				NodeCount:                1,
				RecordSize:               24,
			}
			tt.mutate(&metadata)

			v := verifier{reader: &Reader{Metadata: metadata}}
			require.ErrorContains(t, v.verifyMetadata(), tt.errMsg)
		})
	}
}

func TestVerifyChecksRequiredMetadataKeys(t *testing.T) {
	type field struct {
		key   string
		value []byte
	}
	encodeString := func(s string) []byte {
		return append([]byte{0x40 | byte(len(s))}, s...)
	}
	standard := func() []field {
		return []field{
			{"node_count", []byte{0xc1, 1}},
			{"record_size", []byte{0xa1, 24}},
			{"ip_version", []byte{0xa1, 4}},
			{"binary_format_major_version", []byte{0xa1, 2}},
			{"binary_format_minor_version", []byte{0xa0}},
			{"database_type", encodeString("Test")},
			{
				"description",
				append(append([]byte{0xe1}, encodeString("en")...), encodeString("Test")...),
			},
			{"languages", append([]byte{1, 4}, encodeString("en")...)},
			{"build_epoch", []byte{1, 2, 1}},
		}
	}
	without := func(key string) []field {
		fields := standard()
		return slices.DeleteFunc(fields, func(f field) bool { return f.key == key })
	}
	with := func(key string, value []byte) []field {
		fields := standard()
		for i := range fields {
			if fields[i].key == key {
				fields[i].value = value
			}
		}
		return fields
	}
	encodeMap := func(fields []field) []byte {
		metadata := []byte{0xe0 | byte(len(fields))}
		for _, f := range fields {
			metadata = append(metadata, encodeString(f.key)...)
			metadata = append(metadata, f.value...)
		}
		return metadata
	}
	// pointerAfterMap returns a pointer to the first byte after the metadata
	// map. The map has the same length for each pointer target below 2048.
	pointerAfterMap := func(key string) []byte {
		target := len(encodeMap(with(key, []byte{0x20, 0})))
		return []byte{0x20 | byte(target>>8), byte(target)}
	}

	tests := []struct {
		name   string
		fields []field
		// after holds the bytes that follow the metadata map.
		after []byte
		err   string
	}{
		{name: "standard", fields: standard()},
		{name: "no languages", fields: without("languages")},
		{
			name:   "no build_epoch",
			fields: without("build_epoch"),
			err:    "metadata does not have the required key build_epoch",
		},
		{
			name:   "no binary_format_minor_version",
			fields: without("binary_format_minor_version"),
			err:    "metadata does not have the required key binary_format_minor_version",
		},
		{
			name:   "record_size as Uint32",
			fields: with("record_size", []byte{0xc1, 24}),
			err:    "metadata key record_size - Expected: Uint16 Actual: Uint32",
		},
		{
			name:   "pointer to Uint16 record_size",
			fields: with("record_size", pointerAfterMap("record_size")),
			after:  []byte{0xa1, 24},
		},
		{
			name:   "pointer to Uint32 record_size",
			fields: with("record_size", pointerAfterMap("record_size")),
			after:  []byte{0xc1, 24},
			err:    "metadata key record_size - Expected: Uint16 Actual: Uint32",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Both records of the single 24-bit node point to the data record.
			data := []byte{0, 0, 17, 0, 0, 17}
			data = append(data, make([]byte, dataSectionSeparatorSize)...)
			data = append(data, 0x41, 'X')
			data = append(data, metadataStartMarker...)
			data = append(data, encodeMap(tt.fields)...)
			data = append(data, tt.after...)

			// Open does not check for required keys or encoded types.
			reader, err := OpenBytes(data)
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, reader.Close()) })

			err = reader.Verify()
			if tt.err == "" {
				require.NoError(t, err)
				return
			}
			var invalidErr InvalidDatabaseError
			require.ErrorAs(t, err, &invalidErr)
			require.EqualError(t, err, tt.err)
		})
	}
}

func TestVerifyDataSectionSeparatorOutOfBounds(t *testing.T) {
	v := verifier{reader: &Reader{
		buffer: []byte{0x00},
		Metadata: Metadata{
			NodeCount:  1,
			RecordSize: 32,
		},
	}}

	require.NotPanics(t, func() {
		err := v.verifyDataSectionSeparator()
		assert.Error(t, err)
		assert.ErrorContains(t, err, "unexpected end of database")
	})
}

func TestSearchTreeSizeBytesUsesSafeMultiplicationOrder(t *testing.T) {
	nodeCount := ^uint(0)/16 + 1

	assert.Equal(t, nodeCount*8, searchTreeSizeBytes(nodeCount, 32))
	assert.NotEqual(t, (nodeCount*32)/4, searchTreeSizeBytes(nodeCount, 32))
}
