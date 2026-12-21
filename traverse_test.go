package maxminddb

import (
	"encoding/binary"
	"fmt"
	"iter"
	"math/rand/v2"
	"net/netip"
	"reflect"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/oschwald/maxminddb-golang/v2/internal/decoder"
)

func TestNetworks(t *testing.T) {
	for _, recordSize := range []uint{24, 28, 32} {
		for _, ipVersion := range []uint{4, 6} {
			fileName := testFile(
				fmt.Sprintf("MaxMind-DB-test-ipv%d-%d.mmdb", ipVersion, recordSize),
			)
			reader, err := Open(fileName)
			require.NoError(t, err, "unexpected error while opening database: %v", err)

			for result := range reader.Networks() {
				record := struct {
					IP string `maxminddb:"ip"`
				}{}
				err := result.Decode(&record)
				require.NoError(t, err)

				network := result.Prefix()
				assert.Equal(t, record.IP, network.Addr().String(),
					"expected %s got %s", record.IP, network.Addr().String(),
				)
			}
			require.NoError(t, reader.Close())
		}
	}
}

func TestNetworksWithInvalidSearchTree(t *testing.T) {
	reader, err := Open(testFile("MaxMind-DB-test-broken-search-tree-24.mmdb"))
	require.NoError(t, err, "unexpected error while opening database: %v", err)

	for result := range reader.Networks() {
		var record any
		err = result.Decode(&record)
		if err != nil {
			break
		}
	}
	require.EqualError(t, err, "invalid search tree at 128.128.128.128/32")

	require.NoError(t, reader.Close())
}

type networkTest struct {
	Network  string
	Database string
	Expected []string
	Options  []NetworksOption
}

var tests = []networkTest{
	{
		Network:  "0.0.0.0/0",
		Database: "ipv4",
		Expected: []string{
			"1.1.1.1/32",
			"1.1.1.2/31",
			"1.1.1.4/30",
			"1.1.1.8/29",
			"1.1.1.16/28",
			"1.1.1.32/32",
		},
	},
	{
		// This is intentionally in non-canonical form to test
		// that we handle it correctly.
		Network:  "1.1.1.1/30",
		Database: "ipv4",
		Expected: []string{
			"1.1.1.1/32",
			"1.1.1.2/31",
		},
	},
	{
		Network:  "1.1.1.2/31",
		Database: "ipv4",
		Expected: []string{
			"1.1.1.2/31",
		},
	},
	{
		Network:  "1.1.1.1/32",
		Database: "ipv4",
		Expected: []string{
			"1.1.1.1/32",
		},
	},
	{
		Network:  "1.1.1.2/32",
		Database: "ipv4",
		Expected: []string{
			"1.1.1.2/31",
		},
	},
	{
		Network:  "1.1.1.3/32",
		Database: "ipv4",
		Expected: []string{
			"1.1.1.2/31",
		},
	},
	{
		Network:  "1.1.1.19/32",
		Database: "ipv4",
		Expected: []string{
			"1.1.1.16/28",
		},
	},
	{
		Network:  "255.255.255.0/24",
		Database: "ipv4",
		Expected: []string{},
	},
	{
		Network:  "1.1.1.1/32",
		Database: "mixed",
		Expected: []string{
			"1.1.1.1/32",
		},
	},
	{
		Network:  "255.255.255.0/24",
		Database: "mixed",
		Expected: []string{},
	},
	{
		Network:  "::1:ffff:ffff/128",
		Database: "ipv6",
		Expected: []string{
			"::1:ffff:ffff/128",
		},
	},
	{
		Network:  "::/0",
		Database: "ipv6",
		Expected: []string{
			"::1:ffff:ffff/128",
			"::2:0:0/122",
			"::2:0:40/124",
			"::2:0:50/125",
			"::2:0:58/127",
		},
	},
	{
		Network:  "::2:0:40/123",
		Database: "ipv6",
		Expected: []string{
			"::2:0:40/124",
			"::2:0:50/125",
			"::2:0:58/127",
		},
	},
	{
		Network:  "0:0:0:0:0:ffff:ffff:ff00/120",
		Database: "ipv6",
		Expected: []string{},
	},
	{
		Network:  "0.0.0.0/0",
		Database: "mixed",
		Expected: []string{
			"1.1.1.1/32",
			"1.1.1.2/31",
			"1.1.1.4/30",
			"1.1.1.8/29",
			"1.1.1.16/28",
			"1.1.1.32/32",
		},
	},
	{
		Network:  "0.0.0.0/0",
		Database: "mixed",
		Expected: []string{
			"1.1.1.1/32",
			"1.1.1.2/31",
			"1.1.1.4/30",
			"1.1.1.8/29",
			"1.1.1.16/28",
			"1.1.1.32/32",
		},
	},
	{
		Network:  "::/0",
		Database: "mixed",
		Expected: []string{
			"1.1.1.1/32",
			"1.1.1.2/31",
			"1.1.1.4/30",
			"1.1.1.8/29",
			"1.1.1.16/28",
			"1.1.1.32/32",
			"::1:ffff:ffff/128",
			"::2:0:0/122",
			"::2:0:40/124",
			"::2:0:50/125",
			"::2:0:58/127",
			"::ffff:1.1.1.1/128",
			"::ffff:1.1.1.2/127",
			"::ffff:1.1.1.4/126",
			"::ffff:1.1.1.8/125",
			"::ffff:1.1.1.16/124",
			"::ffff:1.1.1.32/128",
			"2001:0:101:101::/64",
			"2001:0:101:102::/63",
			"2001:0:101:104::/62",
			"2001:0:101:108::/61",
			"2001:0:101:110::/60",
			"2001:0:101:120::/64",
			"2002:101:101::/48",
			"2002:101:102::/47",
			"2002:101:104::/46",
			"2002:101:108::/45",
			"2002:101:110::/44",
			"2002:101:120::/48",
		},
		Options: []NetworksOption{IncludeAliasedNetworks()},
	},
	{
		Network:  "::/0",
		Database: "mixed",
		Expected: []string{
			"1.1.1.1/32",
			"1.1.1.2/31",
			"1.1.1.4/30",
			"1.1.1.8/29",
			"1.1.1.16/28",
			"1.1.1.32/32",
			"::1:ffff:ffff/128",
			"::2:0:0/122",
			"::2:0:40/124",
			"::2:0:50/125",
			"::2:0:58/127",
		},
	},
	{
		Network:  "1.0.0.0/8",
		Database: "mixed",
		Expected: []string{
			"1.0.0.0/16",
			"1.1.0.0/24",
			"1.1.1.0/32",
			"1.1.1.1/32",
			"1.1.1.2/31",
			"1.1.1.4/30",
			"1.1.1.8/29",
			"1.1.1.16/28",
			"1.1.1.32/32",
			"1.1.1.33/32",
			"1.1.1.34/31",
			"1.1.1.36/30",
			"1.1.1.40/29",
			"1.1.1.48/28",
			"1.1.1.64/26",
			"1.1.1.128/25",
			"1.1.2.0/23",
			"1.1.4.0/22",
			"1.1.8.0/21",
			"1.1.16.0/20",
			"1.1.32.0/19",
			"1.1.64.0/18",
			"1.1.128.0/17",
			"1.2.0.0/15",
			"1.4.0.0/14",
			"1.8.0.0/13",
			"1.16.0.0/12",
			"1.32.0.0/11",
			"1.64.0.0/10",
			"1.128.0.0/9",
		},
		Options: []NetworksOption{IncludeNetworksWithoutData()},
	},
	{
		Network:  "1.1.1.16/28",
		Database: "mixed",
		Expected: []string{
			"1.1.1.16/28",
		},
	},
	{
		Network:  "1.1.1.4/30",
		Database: "ipv4",
		Expected: []string{
			"1.1.1.4/30",
		},
	},
}

func TestNetworksWithin(t *testing.T) {
	for _, v := range tests {
		for _, recordSize := range []uint{24, 28, 32} {
			opts := make([]string, 0, len(v.Options))
			for _, o := range v.Options {
				opts = append(opts, runtime.FuncForPC(reflect.ValueOf(o).Pointer()).Name())
			}
			name := fmt.Sprintf(
				"%s-%d: %s, options: %v",
				v.Database,
				recordSize,
				v.Network,
				opts,
			)
			t.Run(name, func(t *testing.T) {
				fileName := testFile(
					fmt.Sprintf("MaxMind-DB-test-%s-%d.mmdb", v.Database, recordSize),
				)
				reader, err := Open(fileName)
				require.NoError(t, err, "unexpected error while opening database: %v", err)

				// We are purposely not using net.ParseCIDR so that we can pass in
				// values that aren't in canonical form.
				parts := strings.Split(v.Network, "/")
				ip, err := netip.ParseAddr(parts[0])
				require.NoError(t, err)
				prefixLength, err := strconv.Atoi(parts[1])
				require.NoError(t, err)
				network, err := ip.Prefix(prefixLength)
				require.NoError(t, err)

				require.NoError(t, err)
				innerIPs := make([]string, 0, len(v.Expected))

				for result := range reader.NetworksWithin(network, v.Options...) {
					record := struct {
						IP string `maxminddb:"ip"`
					}{}
					err := result.Decode(&record)
					require.NoError(t, err)
					innerIPs = append(innerIPs, result.Prefix().String())
				}

				assert.Equal(t, v.Expected, innerIPs)

				require.NoError(t, reader.Close())
			})
		}
	}
}

var geoipTests = []networkTest{
	{
		Network:  "81.2.69.128/26",
		Database: "GeoIP2-Country-Test.mmdb",
		Expected: []string{
			"81.2.69.142/31",
			"81.2.69.144/28",
			"81.2.69.160/27",
		},
	},
}

func TestGeoIPNetworksWithin(t *testing.T) {
	for _, v := range geoipTests {
		fileName := testFile(v.Database)
		reader, err := Open(fileName)
		require.NoError(t, err, "unexpected error while opening database: %v", err)

		prefix, err := netip.ParsePrefix(v.Network)
		require.NoError(t, err)
		innerIPs := make([]string, 0, len(v.Expected))

		for result := range reader.NetworksWithin(prefix) {
			record := struct {
				IP string `maxminddb:"ip"`
			}{}
			err := result.Decode(&record)
			require.NoError(t, err)
			innerIPs = append(innerIPs, result.Prefix().String())
		}

		assert.Equal(t, v.Expected, innerIPs)

		require.NoError(t, reader.Close())
	}
}

func BenchmarkNetworks(b *testing.B) {
	db, err := Open(testFile("GeoIP2-Country-Test.mmdb"))
	require.NoError(b, err)

	for b.Loop() {
		for r := range db.Networks() {
			var rec struct{}
			err = r.Decode(&rec)
			if err != nil {
				b.Error(err)
			}
		}
	}
	require.NoError(b, db.Close(), "error on close")
}

func TestSkipEmptyValues(t *testing.T) {
	// Test with database that has many empty values
	reader, err := Open(testFile("GeoIP2-Anonymous-IP-Test.mmdb"))
	require.NoError(t, err)
	defer reader.Close()

	// Count networks without SkipEmptyValues
	var countWithout, emptyCount int
	for result := range reader.Networks() {
		require.NoError(t, result.Err())
		countWithout++

		if result.Found() {
			var data map[string]any
			err := result.Decode(&data)
			require.NoError(t, err)
			if len(data) == 0 {
				emptyCount++
			}
		}
	}

	// Count networks with SkipEmptyValues
	var countWith int
	for result := range reader.Networks(SkipEmptyValues()) {
		require.NoError(t, result.Err())
		countWith++

		if result.Found() {
			var data map[string]any
			err := result.Decode(&data)
			require.NoError(t, err)
			assert.NotEmpty(t, data, "should not see empty maps with SkipEmptyValues")
		}
	}

	// Verify the option works as expected
	assert.Positive(t, emptyCount, "test database should have empty values")
	assert.Equal(
		t,
		countWithout-emptyCount,
		countWith,
		"SkipEmptyValues should skip exactly the empty values",
	)

	t.Logf("Without SkipEmptyValues: %d networks (%d empty)", countWithout, emptyCount)
	t.Logf("With SkipEmptyValues: %d networks (0 empty)", countWith)
}

func TestSkipEmptyValuesWithNetworksWithin(t *testing.T) {
	tests := []struct {
		name       string
		dbFile     string
		prefix     string
		options    []NetworksOption
		validateFn func(t *testing.T, count, emptyCount int)
	}{
		{
			name:    "NetworksWithin without options on DB with empty values",
			dbFile:  "GeoIP2-Anonymous-IP-Test.mmdb",
			prefix:  "0.0.0.0/0",
			options: nil,
			validateFn: func(t *testing.T, count, emptyCount int) {
				assert.Positive(t, count, "should have networks")
				assert.Positive(t, emptyCount, "should find empty maps")
				t.Logf("Found %d networks, %d empty", count, emptyCount)
			},
		},
		{
			name:    "NetworksWithin with SkipEmptyValues",
			dbFile:  "GeoIP2-Anonymous-IP-Test.mmdb",
			prefix:  "0.0.0.0/0",
			options: []NetworksOption{SkipEmptyValues()},
			validateFn: func(t *testing.T, count, emptyCount int) {
				assert.Positive(t, count, "should have networks")
				assert.Equal(t, 0, emptyCount, "should not find empty maps with SkipEmptyValues")
			},
		},
		{
			name:    "NetworksWithin specific subnet without empty values",
			dbFile:  "GeoIP2-Connection-Type-Test.mmdb",
			prefix:  "1.0.0.0/8",
			options: []NetworksOption{SkipEmptyValues()},
			validateFn: func(t *testing.T, count, _ int) {
				assert.Positive(t, count, "should have networks in 1.0.0.0/8")
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			reader, err := Open(testFile(tt.dbFile))
			require.NoError(t, err)
			defer reader.Close()

			prefix, err := netip.ParsePrefix(tt.prefix)
			require.NoError(t, err)

			var count, emptyCount int
			for result := range reader.NetworksWithin(prefix, tt.options...) {
				require.NoError(t, result.Err())
				count++

				if !result.Found() {
					continue
				}

				var data map[string]any
				err := result.Decode(&data)
				require.NoError(t, err)

				if len(data) == 0 {
					emptyCount++
				}
			}

			tt.validateFn(t, count, emptyCount)
		})
	}
}

func TestSkipEmptyValuesWithOtherOptions(t *testing.T) {
	// Test that SkipEmptyValues works correctly with other options
	reader, err := Open(testFile("GeoIP2-Anonymous-IP-Test.mmdb"))
	require.NoError(t, err)
	defer reader.Close()

	// Test with IncludeNetworksWithoutData - should still skip empty maps
	var count int
	for result := range reader.Networks(IncludeNetworksWithoutData(), SkipEmptyValues()) {
		require.NoError(t, result.Err())
		count++

		if result.Found() {
			var data map[string]any
			err := result.Decode(&data)
			require.NoError(t, err)
			assert.NotEmpty(t, data, "should not see empty maps even with other options")
		}
	}

	assert.Positive(t, count, "should have some networks")
}

func BenchmarkSkipEmptyValues(b *testing.B) {
	db, err := Open(testFile("GeoIP2-Anonymous-IP-Test.mmdb"))
	require.NoError(b, err)
	defer db.Close()

	b.Run("without SkipEmptyValues", func(b *testing.B) {
		for range b.N {
			for r := range db.Networks() {
				if r.Err() != nil {
					b.Fatal(r.Err())
				}
			}
		}
	})

	b.Run("with SkipEmptyValues", func(b *testing.B) {
		for range b.N {
			for r := range db.Networks(SkipEmptyValues()) {
				if r.Err() != nil {
					b.Fatal(r.Err())
				}
			}
		}
	})
}

// TestV4ToV16RoundTrip exercises v4ToV16 and v6ToV4 directly. They are
// only covered indirectly via lookup parity tests, which would not catch
// a regression that swapped byte indices but still produced a
// self-consistent address.
func TestV4ToV16RoundTrip(t *testing.T) {
	tests := []string{
		"0.0.0.0",
		"1.2.3.4",
		"127.0.0.1",
		"192.168.1.1",
		"255.255.255.255",
	}
	for _, s := range tests {
		t.Run(s, func(t *testing.T) {
			v4 := netip.MustParseAddr(s)
			require.True(t, v4.Is4())

			v16 := v4ToV16(v4)
			require.False(t, v16.Is4(),
				"v4ToV16 must produce a 16-byte address, not an Is4 form")

			// The IPv4 octets must land in the last four bytes; everything
			// else must be zero (::/96 mapping per v4ToV16's comment).
			b := v16.As16()
			require.Equal(t, v4.As4(), [4]byte(b[12:]),
				"v4ToV16 must place IPv4 octets at bytes 12-15")
			for i := range 12 {
				require.Zero(t, b[i],
					"v4ToV16 prefix byte %d must be zero", i)
			}

			// Round-trip back via v6ToV4 must yield the original address.
			require.Equal(t, v4, v6ToV4(v16),
				"v6ToV4(v4ToV16(x)) must equal x")
		})
	}
}

// TestNetworksLimitsVisitsWithoutResult uses trees in which both records of
// each node point to the next node. The number of networks doubles with each
// level.
func TestNetworksLimitsVisitsWithoutResult(t *testing.T) {
	const levels uint = 24
	const emptyRecord = levels
	const dataRecord = levels + dataSectionSeparatorSize

	tests := []struct {
		name      string
		leaf      uint
		options   []NetworksOption
		wantError bool
	}{
		{name: "no data", leaf: emptyRecord, wantError: true},
		{
			name:      "skipped empty values",
			leaf:      dataRecord,
			options:   []NetworksOption{SkipEmptyValues()},
			wantError: true,
		},
		{
			name:    "yielded networks without data",
			leaf:    emptyRecord,
			options: []NetworksOption{IncludeNetworksWithoutData()},
		},
		{name: "yielded networks with data", leaf: dataRecord},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			reader := newSearchTreeReader(
				t, 4, appendDoublingSubtree(nil, levels, test.leaf), []byte{0xe0},
			)
			var results uint64
			var lastErr error
			for result := range reader.Networks(test.options...) {
				results++
				lastErr = result.Err()
				// Go past the limit to show that a yield resets the count.
				if lastErr == nil && results > 2*reader.searchTreeVisitLimit() {
					break
				}
			}
			if test.wantError {
				require.ErrorAs(t, lastErr, new(InvalidDatabaseError))
				require.ErrorContains(t, lastErr, "node visits")
				assert.Equal(t, uint64(1), results)
				return
			}
			require.NoError(t, lastErr)
			assert.Greater(t, results, 2*reader.searchTreeVisitLimit())
		})
	}
}

// TestNetworksVisitLimitBoundary uses a subtree that needs one visit less than
// the limit and has no result. The nodes around it bring the visits between two
// results to the limit or above it.
func TestNetworksVisitLimitBoundary(t *testing.T) {
	const (
		subtreeLevels uint = 20
		// Node 0 is only for NetworksWithin, which starts at node 1.
		first     uint = 1
		second    uint = 2
		subtree   uint = 3
		nodeCount      = subtree + subtreeLevels

		noData    = nodeCount
		emptyData = nodeCount + dataSectionSeparatorSize
		data      = emptyData + 1
	)

	leaves := []struct {
		name    string
		yielded uint
		skipped uint
		options []NetworksOption
	}{
		{name: "data", yielded: data, skipped: noData},
		{
			name:    "no data",
			yielded: noData,
			skipped: emptyData,
			options: []NetworksOption{IncludeNetworksWithoutData(), SkipEmptyValues()},
		},
	}
	for _, leaf := range leaves {
		trees := []struct {
			name       string
			first      [2]uint
			second     [2]uint
			want       []string
			wantWithin []string
			wantError  bool
		}{
			{
				name:       "visits before a result do not count for the next",
				first:      [2]uint{second, leaf.yielded},
				second:     [2]uint{leaf.yielded, subtree},
				want:       []string{"0.0.0.0/2", "128.0.0.0/1"},
				wantWithin: []string{"128.0.0.0/3", "192.0.0.0/2"},
			},
			{
				name:       "result at the limit",
				first:      [2]uint{leaf.yielded, second},
				second:     [2]uint{subtree, leaf.yielded},
				want:       []string{"0.0.0.0/1", "192.0.0.0/2"},
				wantWithin: []string{"128.0.0.0/2", "224.0.0.0/3"},
			},
			{
				name:      "last node above the limit without a result",
				first:     [2]uint{subtree, second},
				second:    [2]uint{leaf.skipped, leaf.skipped},
				wantError: true,
			},
			{
				name:      "last node above the limit with a result",
				first:     [2]uint{subtree, second},
				second:    [2]uint{leaf.yielded, leaf.skipped},
				wantError: true,
			},
		}
		for _, tree := range trees {
			check := func(t *testing.T, networks iter.Seq[Result], want []string) {
				t.Helper()
				var got []string
				var lastErr error
				for result := range networks {
					require.NoError(t, lastErr, "result after an error")
					lastErr = result.Err()
					if lastErr == nil {
						got = append(got, result.Prefix().String())
					}
				}
				assert.Equal(t, want, got)
				if tree.wantError {
					require.ErrorAs(t, lastErr, new(InvalidDatabaseError))
					require.ErrorContains(t, lastErr, "node visits")
					return
				}
				require.NoError(t, lastErr)
			}
			nodes := appendDoublingSubtree(
				[][2]uint{{leaf.skipped, first}, tree.first, tree.second},
				subtreeLevels,
				leaf.skipped,
			)
			dataSection := []byte{0xe0, 0x41, 'a'}

			t.Run(leaf.name+"/"+tree.name+"/NetworksWithin", func(t *testing.T) {
				reader := newSearchTreeReader(t, 4, nodes, dataSection)
				require.Equal(t, uint64(1)<<subtreeLevels, reader.searchTreeVisitLimit())
				prefix := netip.MustParsePrefix("128.0.0.0/1")
				check(t, reader.NetworksWithin(prefix, leaf.options...), tree.wantWithin)
			})
			t.Run(leaf.name+"/"+tree.name+"/Networks", func(t *testing.T) {
				// Without node 0, the iteration starts at the same node.
				nodes := slices.Clone(nodes)
				nodes[0] = nodes[first]
				reader := newSearchTreeReader(t, 4, nodes, dataSection)
				check(t, reader.Networks(leaf.options...), tree.want)
			})
		}
	}
}

// TestNetworksVisitLimitMatchesModel compares the iterator with a recursive
// walk of random trees that share nodes. The error must replace exactly the
// first result, or the end, that needs more visits than the limit.
func TestNetworksVisitLimitMatchesModel(t *testing.T) {
	const (
		trees = 50_000
		// A tree with shared nodes can have a very large number of networks.
		maxResults = 200
	)
	//nolint:gosec // The test needs the same trees in each run.
	random := rand.New(rand.NewPCG(1, 2))
	dataSection := []byte{0xe0, 0x41, 'a'}
	var limitErrors, resultsAtLimit, endsAtLimit int

	for i := range trees {
		ipVersion := uint(4)
		if random.IntN(4) == 0 {
			ipVersion = 6
		}
		nodes := randomSearchTree(random, ipVersion)
		reader := newSearchTreeReader(t, ipVersion, nodes, dataSection)
		prefix := allIPv4
		if ipVersion == 6 {
			prefix = allIPv6
		}
		if random.IntN(2) == 0 {
			prefix = randomPrefix(random, ipVersion)
		}

		model := networksModel{
			nodes:      nodes,
			ipVersion:  ipVersion,
			visitLimit: 1 + random.Uint64N(20),
			maxResults: maxResults,
		}
		var options []NetworksOption
		if random.IntN(2) == 0 {
			model.includeAliased = true
			options = append(options, IncludeAliasedNetworks())
		}
		if random.IntN(3) == 0 {
			model.includeEmpty = true
			options = append(options, IncludeNetworksWithoutData())
		}
		if random.IntN(2) == 0 {
			model.skipEmptyValues = true
			options = append(options, SkipEmptyValues())
		}
		model.run(prefix)

		var got []string
		for result := range reader.networksWithin(prefix, model.visitLimit, options) {
			if err := result.Err(); err != nil {
				require.ErrorContains(t, err, "node visits")
				got = append(got, "limit")
				continue
			}
			got = append(got, fmt.Sprint(result.Prefix(), " ", result.Found()))
			if len(got) == maxResults {
				break
			}
		}
		require.Equal(
			t, model.results, got,
			"tree %d: nodes %v, prefix %s, model %+v", i, nodes, prefix, model,
		)
		if model.limited {
			limitErrors++
		}
		resultsAtLimit += model.resultsAtLimit
		if model.endAtLimit {
			endsAtLimit++
		}
	}
	// The trees must cover both sides of the limit.
	assert.Greater(t, limitErrors, 100)
	assert.Greater(t, resultsAtLimit, 100)
	assert.Greater(t, endsAtLimit, 100)
}

// networksModel states which results the iterator must yield. It is a plain
// recursive walk that counts the visited nodes since the last result.
type networksModel struct {
	nodes           [][2]uint
	results         []string
	ipVersion       uint
	visitLimit      uint64
	visits          uint64
	maxResults      int
	resultsAtLimit  int
	includeAliased  bool
	includeEmpty    bool
	skipEmptyValues bool
	limited         bool
	endAtLimit      bool
}

func (m *networksModel) run(prefix netip.Prefix) {
	ip := prefix.Addr()
	stopBit := prefix.Bits()
	pointer := uint(0)
	bit := 0
	if ip.Is4() {
		ip = v4ToV16(ip)
		stopBit += 96
		if m.ipVersion == 4 {
			bit = 96
		}
	}
	// The nodes above the prefix do not count.
	ipBytes := ip.As16()
	for bit < stopBit && pointer < uint(len(m.nodes)) && !m.isSkippedAlias(pointer, ip) {
		pointer = m.nodes[pointer][ipBytes[bit/8]>>(7-bit%8)&1]
		bit++
	}
	start := netip.PrefixFrom(ip, bit).Masked()
	if m.walk(pointer, start.Addr(), bit) {
		m.endAtLimit = m.visits == m.visitLimit
	}
}

// walk returns false if the iteration must stop.
func (m *networksModel) walk(pointer uint, ip netip.Addr, bit int) bool {
	nodeCount := uint(len(m.nodes))
	emptyValue := nodeCount + dataSectionSeparatorSize
	if m.isSkippedAlias(pointer, ip) ||
		pointer == nodeCount && !m.includeEmpty ||
		pointer == emptyValue && m.skipEmptyValues {
		return true
	}
	if pointer >= nodeCount {
		network := netip.PrefixFrom(ip, bit)
		if bit >= 96 && isInIPv4Subtree(ip) {
			network = netip.PrefixFrom(v6ToV4(ip), bit-96)
		}
		if m.visits == m.visitLimit {
			m.resultsAtLimit++
		}
		m.results = append(m.results, fmt.Sprint(network, " ", pointer > nodeCount))
		m.visits = 0
		return len(m.results) < m.maxResults
	}
	m.visits++
	if m.visits > m.visitLimit {
		m.results = append(m.results, "limit")
		m.limited = true
		return false
	}
	right := ip.As16()
	right[bit/8] |= 1 << (7 - bit%8)
	return m.walk(m.nodes[pointer][0], ip, bit+1) &&
		m.walk(m.nodes[pointer][1], netip.AddrFrom16(right), bit+1)
}

func (m *networksModel) isSkippedAlias(pointer uint, ip netip.Addr) bool {
	return m.ipVersion == 6 && !m.includeAliased && pointer == 96 && !isInIPv4Subtree(ip)
}

// randomSearchTree returns a tree that has no cycle and is not too deep. In an
// IPv6 tree, node 96 is the root of the IPv4 subtree.
func randomSearchTree(random *rand.Rand, ipVersion uint) [][2]uint {
	ipv4Root := uint(0)
	if ipVersion == 6 {
		ipv4Root = 96
	}
	nodeCount := ipv4Root + 1 + random.UintN(24)
	maxStep := 1 + random.UintN(4)
	leafPercent := random.UintN(70)
	yieldedPercent := random.UintN(60)

	pointer := func(node uint) uint {
		child := max(node+1, ipv4Root) + random.UintN(maxStep)
		if child < nodeCount && random.UintN(100) >= leafPercent {
			return child
		}
		if random.UintN(100) >= yieldedPercent {
			return nodeCount
		}
		// The first data record is an empty map, and the second is a string.
		return nodeCount + dataSectionSeparatorSize + random.UintN(2)
	}
	nodes := make([][2]uint, nodeCount)
	for node := range nodeCount {
		nodes[node] = [2]uint{pointer(node), pointer(node)}
		if node < ipv4Root {
			nodes[node][0] = node + 1
		}
	}
	return nodes
}

func randomPrefix(random *rand.Rand, ipVersion uint) netip.Prefix {
	if ipVersion == 4 || random.IntN(2) == 0 {
		var ip [4]byte
		binary.BigEndian.PutUint32(ip[:], random.Uint32())
		return netip.PrefixFrom(netip.AddrFrom4(ip), random.IntN(12)).Masked()
	}
	// One set bit gives an address below one of the right records of the first
	// 96 nodes.
	var ip [16]byte
	bit := random.IntN(96)
	ip[bit/8] = 1 << (7 - bit%8)
	return netip.PrefixFrom(netip.AddrFrom16(ip), random.IntN(129)).Masked()
}

// appendDoublingSubtree appends nodes in which both records point to the next
// node. Both records of the last node are leaf. A walk visits 2^levels - 1 nodes.
func appendDoublingSubtree(nodes [][2]uint, levels, leaf uint) [][2]uint {
	for level := range levels {
		child := uint(len(nodes)) + 1
		if level == levels-1 {
			child = leaf
		}
		nodes = append(nodes, [2]uint{child, child})
	}
	return nodes
}

func newSearchTreeReader(
	t *testing.T,
	ipVersion uint,
	nodes [][2]uint,
	dataSection []byte,
) *Reader {
	t.Helper()
	buffer := make([]byte, 0, len(nodes)*6+dataSectionSeparatorSize+len(dataSection))
	for _, node := range nodes {
		for _, pointer := range node {
			buffer = append(buffer, byte(pointer>>16), byte(pointer>>8), byte(pointer))
		}
	}
	buffer = append(buffer, make([]byte, dataSectionSeparatorSize)...)
	buffer = append(buffer, dataSection...)
	reader := &Reader{
		buffer:          buffer,
		decoder:         decoder.New(dataSection),
		dataSectionSize: uint(len(dataSection)),
		nodeOffsetMult:  6,
		Metadata: Metadata{
			IPVersion:  ipVersion,
			NodeCount:  uint(len(nodes)),
			RecordSize: 24,
		},
	}
	require.NoError(t, reader.setIPv4Start())
	return reader
}
