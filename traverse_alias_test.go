package maxminddb

import (
	"fmt"
	"net/netip"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNetworksSharingIPv6DataRecord(t *testing.T) {
	// Both children of the single 24-bit node point to the same data record.
	// Traversing toward ::/96 stops at this record, not an IPv4 subtree.
	data := []byte{0, 0, 17, 0, 0, 17}
	data = append(data, make([]byte, dataSectionSeparatorSize)...)
	data = append(data, 0x41, 'X')
	data = append(data, metadataStartMarker...)

	encodeString := func(s string) []byte {
		return append([]byte{0x40 | byte(len(s))}, s...)
	}
	fields := []struct {
		key   string
		value []byte
	}{
		{"node_count", []byte{0xc1, 1}},
		{"record_size", []byte{0xa1, 24}},
		{"ip_version", []byte{0xa1, 6}},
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
	data = append(data, 0xe0|byte(len(fields)))
	for _, field := range fields {
		data = append(data, encodeString(field.key)...)
		data = append(data, field.value...)
	}

	reader, err := OpenBytes(data)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, reader.Close()) })
	require.NoError(t, reader.Verify())

	for _, ip := range []string{"::", "8000::"} {
		var value string
		require.NoError(t, reader.Lookup(netip.MustParseAddr(ip)).Decode(&value))
		require.Equal(t, "X", value)
	}

	for _, includeAliases := range []bool{false, true} {
		name := "default"
		var options []NetworksOption
		if includeAliases {
			name = "include aliases"
			options = []NetworksOption{IncludeAliasedNetworks()}
		}
		t.Run(name, func(t *testing.T) {
			for _, test := range []struct {
				name     string
				prefix   string
				expected []string
			}{
				{"Networks", "", []string{"::/1", "8000::/1"}},
				{"NetworksWithin all", "::/0", []string{"::/1", "8000::/1"}},
				{"NetworksWithin shared record", "8000::/1", []string{"8000::/1"}},
				{"NetworksWithin contained prefix", "9000::/16", []string{"8000::/1"}},
			} {
				t.Run(test.name, func(t *testing.T) {
					networks := reader.Networks(options...)
					if test.prefix != "" {
						networks = reader.NetworksWithin(
							netip.MustParsePrefix(test.prefix),
							options...,
						)
					}
					var prefixes []string
					for result := range networks {
						require.NoError(t, result.Err())
						var value string
						require.NoError(t, result.Decode(&value))
						assert.Equal(t, "X", value)
						prefixes = append(prefixes, result.Prefix().String())
					}
					assert.Equal(t, test.expected, prefixes)
				})
			}
		})
	}
}

func TestNetworksWithinSkipsAliasesBelowAliasRoot(t *testing.T) {
	for _, recordSize := range []uint{24, 28, 32} {
		t.Run(fmt.Sprintf("record size %d", recordSize), func(t *testing.T) {
			reader, err := Open(
				testFile(fmt.Sprintf("MaxMind-DB-test-mixed-%d.mmdb", recordSize)),
			)
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, reader.Close()) })

			count := func(t *testing.T, prefix string, options ...NetworksOption) int {
				t.Helper()
				n := 0
				networks := reader.NetworksWithin(netip.MustParsePrefix(prefix), options...)
				for result := range networks {
					require.NoError(t, result.Err())
					n++
				}
				return n
			}

			for _, test := range []struct {
				prefix  string
				aliased int
			}{
				{"2002::/16", 6},
				{"2002:100::/24", 6},
				{"2002:101:101::/48", 1},
				{"::ffff:0:0/96", 6},
				{"::ffff:1.0.0.0/104", 6},
				{"::ffff:1.1.1.1/128", 1},
				{"2001::/32", 6},
				{"2001:0:100::/40", 6},
			} {
				t.Run(test.prefix, func(t *testing.T) {
					assert.Zero(t, count(t, test.prefix))
					assert.Zero(t, count(t, test.prefix, IncludeNetworksWithoutData()))
					assert.Equal(t, test.aliased, count(t, test.prefix, IncludeAliasedNetworks()))
				})
			}

			// The IPv4 subtree and the IPv6 networks outside the aliases stay visible.
			assert.Equal(t, 6, count(t, "1.0.0.0/8"))
			assert.Equal(t, 6, count(t, "::1.0.0.0/104"))
			assert.Equal(t, 1, count(t, "::1:ffff:ffff/128"))

			// An IPv6 prefix inside ::/96 selects part of the IPv4 subtree.
			assert.Equal(t, 1, count(t, "::1.1.1.1/128"))
			assert.Zero(t, count(t, "::255.255.255.0/120"))

			// The search for a prefix outside the aliases ends at an empty record.
			assert.Zero(t, count(t, "ffff::/16"))
			assert.Equal(t, 1, count(t, "ffff::/16", IncludeNetworksWithoutData()))

			// The search reaches a record outside the aliases above the depth of
			// the prefix.
			for result := range reader.NetworksWithin(netip.MustParsePrefix("::2:0:1/128")) {
				require.NoError(t, result.Err())
				assert.Equal(t, "::2:0:0/122", result.Prefix().String())
			}
			assert.Equal(t, 1, count(t, "::2:0:1/128"))
		})
	}
}

func TestStartNodeSkippingAliasesInvalidTree(t *testing.T) {
	ip := netip.MustParseAddr("2002::")
	for _, recordSize := range []uint{24, 28, 32} {
		t.Run(fmt.Sprintf("short buffer, record size %d", recordSize), func(t *testing.T) {
			// The buffer is one byte too short for the single node.
			r := &Reader{
				buffer:    make([]byte, recordSize/4-1),
				Metadata:  Metadata{NodeCount: 1, RecordSize: recordSize},
				ipv4Start: 1,
			}
			_, _, err := r.startNodeSkippingAliases(ip, 16)
			require.ErrorContains(t, err, "bounds check failed during tree traversal")
		})
	}

	t.Run("unsupported record size", func(t *testing.T) {
		r := &Reader{
			buffer:    make([]byte, 8),
			Metadata:  Metadata{NodeCount: 1, RecordSize: 20},
			ipv4Start: 1,
		}
		_, _, err := r.startNodeSkippingAliases(ip, 16)
		require.EqualError(t, err, "unsupported record size: 20")
	})
}
