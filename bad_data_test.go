package maxminddb

import (
	"math/bits"
	"net/netip"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestBadDataFixtures(t *testing.T) {
	tests := []struct {
		name             string
		openError        string
		openInvalid      bool
		verifyError      string
		lookupIP         string
		lookupError      string
		decodeError      string
		iterateCount     int
		iterateError     string
		iterateDecodeErr string
	}{
		{
			name:         "libmaxminddb/libmaxminddb-corrupt-search-tree.mmdb",
			verifyError:  "description - Expected: non-empty map",
			iterateCount: 2,
		},
		{
			name:             "libmaxminddb/libmaxminddb-deep-array-nesting.mmdb",
			verifyError:      "description - Expected: non-empty map",
			lookupIP:         "1.1.1.1",
			decodeError:      "exceeded maximum data structure depth",
			iterateCount:     2,
			iterateDecodeErr: "exceeded maximum data structure depth",
		},
		{
			name:             "libmaxminddb/libmaxminddb-deep-nesting.mmdb",
			verifyError:      "description - Expected: non-empty map",
			lookupIP:         "1.1.1.1",
			decodeError:      "exceeded maximum data structure depth",
			iterateCount:     2,
			iterateDecodeErr: "exceeded maximum data structure depth",
		},
		{
			name:         "libmaxminddb/libmaxminddb-empty-array-last-in-metadata.mmdb",
			verifyError:  "description - Expected: non-empty map",
			iterateCount: 2,
		},
		{
			name:         "libmaxminddb/libmaxminddb-empty-map-last-in-metadata.mmdb",
			verifyError:  "description - Expected: non-empty map",
			iterateCount: 2,
		},
		{
			name:      "libmaxminddb/libmaxminddb-offset-integer-overflow.mmdb",
			openError: "unexpected end of database",
		},
		{
			name:             "libmaxminddb/libmaxminddb-oversized-array.mmdb",
			verifyError:      "description - Expected: non-empty map",
			lookupIP:         "1.1.1.1",
			decodeError:      "maximum decoded record size",
			iterateCount:     1,
			iterateDecodeErr: "maximum decoded record size",
		},
		{
			name:             "libmaxminddb/libmaxminddb-oversized-map.mmdb",
			verifyError:      "description - Expected: non-empty map",
			lookupIP:         "1.1.1.1",
			decodeError:      "maximum decoded record size",
			iterateCount:     1,
			iterateDecodeErr: "maximum decoded record size",
		},
		{
			name:        "libmaxminddb/libmaxminddb-repeated-description-key.mmdb",
			openError:   `repeated key "en" in the metadata description map`,
			openInvalid: true,
		},
		{
			name:        "libmaxminddb/libmaxminddb-repeated-metadata-key.mmdb",
			openError:   `repeated key "database_type" in the metadata map`,
			openInvalid: true,
		},
		{
			name:        "libmaxminddb/libmaxminddb-repeated-node-count.mmdb",
			openError:   `repeated key "node_count" in the metadata map`,
			openInvalid: true,
		},
		{
			name:        "libmaxminddb/libmaxminddb-repeated-pointer-key.mmdb",
			openError:   `repeated key "database_type" in the metadata map`,
			openInvalid: true,
		},
		{
			name:         "libmaxminddb/libmaxminddb-uint64-max-epoch.mmdb",
			verifyError:  "description - Expected: non-empty map",
			iterateCount: 2,
		},
		{
			name:      "maxminddb-golang/cyclic-data-structure.mmdb",
			openError: "path /record_size: unexpected end of database",
		},
		{
			name:      "maxminddb-golang/invalid-bytes-length.mmdb",
			openError: "path /description/en: unexpected end of database",
		},
		{
			name:      "maxminddb-golang/invalid-data-record-offset.mmdb",
			openError: "unknown type: 263",
		},
		{
			name:      "maxminddb-golang/invalid-map-key-length.mmdb",
			openError: "path /record_size: unexpected end of database",
		},
		{
			name:      "maxminddb-golang/invalid-string-length.mmdb",
			openError: "path /description: unexpected end of database",
		},
		{
			name:      "maxminddb-golang/metadata-is-an-uint128.mmdb",
			openError: "unexpected end of database",
		},
		{
			name:      "maxminddb-golang/unexpected-bytes.mmdb",
			openError: "cannot unmarshal [] ([]uint8) into type []string",
		},
		{
			name:         "maxminddb-python/bad-unicode-in-map-key.mmdb",
			verifyError:  "search tree is corrupt",
			lookupIP:     "0.0.0.0",
			lookupError:  "search tree is corrupt",
			decodeError:  "search tree is corrupt",
			iterateCount: 1,
			iterateError: "search tree is corrupt",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Skip uint64-max-epoch test on 32-bit architectures: the test fails as
			// BuildEpoch is defined as a uint type (ie. 32 bits), leading to error:
			// cannot unmarshal 18446744073709551615 (uint64) into type uint
			if bits.UintSize == 32 {
				if tt.name == "libmaxminddb/libmaxminddb-uint64-max-epoch.mmdb" {
					t.Skip("Skipping on 32-bit architectures")
				}
			}

			reader, err := Open(badDataFile(tt.name))
			if tt.openError != "" {
				require.ErrorContains(t, err, tt.openError)
				if tt.openInvalid {
					var invalidErr InvalidDatabaseError
					require.ErrorAs(t, err, &invalidErr)
				}
				return
			}

			require.NoError(t, err)
			t.Cleanup(func() {
				require.NoError(t, reader.Close())
			})

			if tt.verifyError != "" {
				require.ErrorContains(t, reader.Verify(), tt.verifyError)
			}

			if tt.lookupIP != "" {
				result := reader.Lookup(netip.MustParseAddr(tt.lookupIP))
				if tt.lookupError != "" {
					require.ErrorContains(t, result.Err(), tt.lookupError)
				} else {
					require.NoError(t, result.Err())
				}

				var value any
				if tt.decodeError != "" {
					require.ErrorContains(t, result.Decode(&value), tt.decodeError)
				} else {
					require.NoError(t, result.Decode(&value))
				}
			}

			if tt.iterateCount == 0 {
				return
			}

			count := 0
			sawIterError := false
			sawIterDecodeError := false
			for iterResult := range reader.Networks(IncludeNetworksWithoutData()) {
				count++
				if tt.iterateError != "" && iterResult.Err() != nil {
					require.ErrorContains(t, iterResult.Err(), tt.iterateError)
					sawIterError = true
					break
				}

				require.NoError(t, iterResult.Err())

				var iterValue any
				if tt.iterateDecodeErr != "" {
					err = iterResult.Decode(&iterValue)
					if err != nil {
						require.ErrorContains(t, err, tt.iterateDecodeErr)
						sawIterDecodeError = true
						break
					}
					continue
				}

				require.NoError(t, iterResult.Decode(&iterValue))
			}

			require.Equal(t, tt.iterateCount, count)
			if tt.iterateError != "" {
				require.True(t, sawIterError)
			}
			if tt.iterateDecodeErr != "" {
				require.True(t, sawIterDecodeError)
			}
		})
	}
}

func TestReadNodePairBySizeRejectsShortBuffers(t *testing.T) {
	tests := []struct {
		name       string
		buffer     []byte
		recordSize uint
	}{
		{name: "24-bit", buffer: []byte{0x01, 0x02, 0x03, 0x04, 0x05}, recordSize: 24},
		{name: "28-bit", buffer: []byte{0x01, 0x02, 0x03, 0x04, 0x05, 0x06}, recordSize: 28},
		{name: "32-bit", buffer: []byte{0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07}, recordSize: 32},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, _, err := readNodePairBySize(tt.buffer, 0, tt.recordSize)
			require.ErrorContains(t, err, "bounds check failed")
		})
	}
}

func TestTraverseTreeRejectsShortBuffers(t *testing.T) {
	tests := []struct {
		name       string
		buffer     []byte
		recordSize uint
	}{
		{name: "24-bit", buffer: []byte{0x01, 0x02}, recordSize: 24},
		{name: "28-bit", buffer: []byte{0x01, 0x02, 0x03}, recordSize: 28},
		{name: "32-bit", buffer: []byte{0x01, 0x02, 0x03}, recordSize: 32},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			reader := &Reader{
				buffer:   tt.buffer,
				Metadata: Metadata{NodeCount: 1, RecordSize: tt.recordSize},
			}
			ip := netip.MustParseAddr("1.1.1.1")

			var err error
			switch tt.recordSize {
			case 24:
				_, _, err = reader.traverseTree24(ip, 0, 1)
			case 28:
				_, _, err = reader.traverseTree28(ip, 0, 1)
			case 32:
				_, _, err = reader.traverseTree32(ip, 0, 1)
			default:
				t.Fatalf("unexpected record size %d", tt.recordSize)
			}
			require.ErrorContains(t, err, "bounds check failed")
		})
	}
}
