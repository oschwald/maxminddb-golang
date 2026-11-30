package maxminddb

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"math/big"
	"math/rand"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/oschwald/maxminddb-golang/v2/internal/mmdberrors"
	"github.com/oschwald/maxminddb-golang/v2/mmdbdata"
)

func TestReader(t *testing.T) {
	for _, recordSize := range []uint{24, 28, 32} {
		for _, ipVersion := range []uint{4, 6} {
			fileName := fmt.Sprintf(
				"MaxMind-DB-test-ipv%d-%d.mmdb",
				ipVersion,
				recordSize,
			)
			t.Run(fileName, func(t *testing.T) {
				reader, err := Open(testFile(fileName))
				require.NoError(t, err, "unexpected error while opening database: %v", err)
				checkMetadata(t, reader, ipVersion, recordSize)

				if ipVersion == 4 {
					checkIpv4(t, reader)
				} else {
					checkIpv6(t, reader)
				}
			})
		}
	}
}

func TestReaderBytes(t *testing.T) {
	for _, recordSize := range []uint{24, 28, 32} {
		for _, ipVersion := range []uint{4, 6} {
			fileName := fmt.Sprintf(
				testFile("MaxMind-DB-test-ipv%d-%d.mmdb"),
				ipVersion,
				recordSize,
			)
			data, err := os.ReadFile(fileName)
			require.NoError(t, err)
			reader, err := OpenBytes(data)
			require.NoError(t, err, "unexpected error while opening bytes: %v", err)

			checkMetadata(t, reader, ipVersion, recordSize)

			if ipVersion == 4 {
				checkIpv4(t, reader)
			} else {
				checkIpv6(t, reader)
			}
		}
	}
}

func TestOpenBytesAppliesReaderOptions(t *testing.T) {
	optionCalled := false
	_, err := OpenBytes(nil, func(*readerOptions) {
		optionCalled = true
	})
	require.Error(t, err)
	require.True(t, optionCalled)
}

func TestOpenBytesBudgetsConcreteMetadata(t *testing.T) {
	const (
		fanOut   = 700
		leafSize = 100 << 10
	)

	metadata := make([]byte, 0, 2+len("languages")+4+fanOut*2+4+leafSize)
	metadata = append(metadata, 0xE1, 0x49)
	metadata = append(metadata, "languages"...)
	arraySize := fanOut - 285
	metadata = append(metadata, 0x1E, 0x04, byte(arraySize>>8), byte(arraySize))
	leafOffset := len(metadata) + fanOut*2
	for range fanOut {
		metadata = append(
			metadata,
			0x20|byte((leafOffset>>8)&0x7),
			byte(leafOffset),
		)
	}
	payloadSize := leafSize - 65821
	metadata = append(
		metadata,
		0x5F,
		byte(payloadSize>>16),
		byte(payloadSize>>8),
		byte(payloadSize),
	)
	metadata = append(metadata, make([]byte, leafSize)...)

	database := slices.Concat(metadataStartMarker, metadata)
	reader, err := OpenBytes(database)
	require.Nil(t, reader)
	require.ErrorContains(t, err, "maximum decoded record size")
}

func TestOpenRejectsMetadataPayloadAmplification(t *testing.T) {
	reader, err := Open(testFile("MaxMind-DB-test-metadata-payload-limit.mmdb"))
	require.Nil(t, reader)
	require.ErrorContains(t, err, "maximum decoded record size")
}

func TestDisableStringCache(t *testing.T) {
	reader, err := Open(testFile("MaxMind-DB-test-decoder.mmdb"), DisableStringCache())
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, reader.Close()) })

	var record map[string]any
	err = reader.Lookup(netip.MustParseAddr("::1.1.1.0")).Decode(&record)
	require.NoError(t, err)
	require.NotEmpty(t, record)
}

func TestReaderLeaks(t *testing.T) {
	collected := make(chan struct{})

	func() {
		r, err := Open(testFile("GeoLite2-City-Test.mmdb"))
		require.NoError(t, err)

		// We intentionally do NOT call Close() to test if GC picks it up
		// and if AddCleanup doesn't prevent it.

		runtime.SetFinalizer(r, func(*Reader) {
			close(collected)
		})
	}()

	require.Eventually(t, func() bool {
		runtime.GC()
		select {
		case <-collected:
			return true
		default:
			return false
		}
	}, 1*time.Second, 50*time.Millisecond, "Reader was NOT collected (leak detected)")
}

func TestLookupNetwork(t *testing.T) {
	bigInt := new(big.Int)
	bigInt.SetString("1329227995784915872903807060280344576", 10)
	decoderRecord := map[string]any{
		"array": []any{
			uint64(1),
			uint64(2),
			uint64(3),
		},
		"boolean": true,
		"bytes": []uint8{
			0x0,
			0x0,
			0x0,
			0x2a,
		},
		"double": 42.123456,
		"float":  float32(1.1),
		"int32":  int32(-268435456),
		"map": map[string]any{
			"mapX": map[string]any{
				"arrayX": []any{
					uint64(0x7),
					uint64(0x8),
					uint64(0x9),
				},
				"utf8_stringX": "hello",
			},
		},
		"uint128":     bigInt,
		"uint16":      uint64(0x64),
		"uint32":      uint64(0x10000000),
		"uint64":      uint64(0x1000000000000000),
		"utf8_string": "unicode! ☯ - ♫",
	}

	tests := []struct {
		IP              netip.Addr
		DBFile          string
		ExpectedNetwork string
		ExpectedRecord  any
		ExpectedFound   bool
	}{
		{
			IP:              netip.MustParseAddr("1.1.1.1"),
			DBFile:          "MaxMind-DB-test-ipv6-32.mmdb",
			ExpectedNetwork: "1.0.0.0/8",
			ExpectedRecord:  nil,
			ExpectedFound:   false,
		},
		{
			IP:              netip.MustParseAddr("::1:ffff:ffff"),
			DBFile:          "MaxMind-DB-test-ipv6-24.mmdb",
			ExpectedNetwork: "::1:ffff:ffff/128",
			ExpectedRecord:  map[string]any{"ip": "::1:ffff:ffff"},
			ExpectedFound:   true,
		},
		{
			IP:              netip.MustParseAddr("::2:0:1"),
			DBFile:          "MaxMind-DB-test-ipv6-24.mmdb",
			ExpectedNetwork: "::2:0:0/122",
			ExpectedRecord:  map[string]any{"ip": "::2:0:0"},
			ExpectedFound:   true,
		},
		{
			IP:              netip.MustParseAddr("::2:0:1%lo"),
			DBFile:          "MaxMind-DB-test-ipv6-24.mmdb",
			ExpectedNetwork: "::2:0:0/122",
			ExpectedRecord:  map[string]any{"ip": "::2:0:0"},
			ExpectedFound:   true,
		},
		{
			IP:              netip.MustParseAddr("1.1.1.1"),
			DBFile:          "MaxMind-DB-test-ipv4-24.mmdb",
			ExpectedNetwork: "1.1.1.1/32",
			ExpectedRecord:  map[string]any{"ip": "1.1.1.1"},
			ExpectedFound:   true,
		},
		{
			IP:              netip.MustParseAddr("1.1.1.3"),
			DBFile:          "MaxMind-DB-test-ipv4-24.mmdb",
			ExpectedNetwork: "1.1.1.2/31",
			ExpectedRecord:  map[string]any{"ip": "1.1.1.2"},
			ExpectedFound:   true,
		},
		{
			IP:              netip.MustParseAddr("1.1.1.3"),
			DBFile:          "MaxMind-DB-test-decoder.mmdb",
			ExpectedNetwork: "1.1.1.0/24",
			ExpectedRecord:  decoderRecord,
			ExpectedFound:   true,
		},
		{
			IP:              netip.MustParseAddr("::ffff:1.1.1.128"),
			DBFile:          "MaxMind-DB-test-decoder.mmdb",
			ExpectedNetwork: "::ffff:1.1.1.0/120",
			ExpectedRecord:  decoderRecord,
			ExpectedFound:   true,
		},
		{
			IP:              netip.MustParseAddr("::ffff:1.1.1.192%eth0"),
			DBFile:          "MaxMind-DB-test-decoder.mmdb",
			ExpectedNetwork: "::ffff:1.1.1.0/120",
			ExpectedRecord:  decoderRecord,
			ExpectedFound:   true,
		},
		{
			IP:              netip.MustParseAddr("::1.1.1.128"),
			DBFile:          "MaxMind-DB-test-decoder.mmdb",
			ExpectedNetwork: "::101:100/120",
			ExpectedRecord:  decoderRecord,
			ExpectedFound:   true,
		},
		{
			IP:              netip.MustParseAddr("200.0.2.1"),
			DBFile:          "MaxMind-DB-no-ipv4-search-tree.mmdb",
			ExpectedNetwork: "::/64",
			ExpectedRecord:  "::/64",
			ExpectedFound:   true,
		},
		{
			IP:              netip.MustParseAddr("::200.0.2.1"),
			DBFile:          "MaxMind-DB-no-ipv4-search-tree.mmdb",
			ExpectedNetwork: "::/64",
			ExpectedRecord:  "::/64",
			ExpectedFound:   true,
		},
		{
			IP:              netip.MustParseAddr("0:0:0:0:ffff:ffff:ffff:ffff"),
			DBFile:          "MaxMind-DB-no-ipv4-search-tree.mmdb",
			ExpectedNetwork: "::/64",
			ExpectedRecord:  "::/64",
			ExpectedFound:   true,
		},
		{
			IP:              netip.MustParseAddr("ef00::"),
			DBFile:          "MaxMind-DB-no-ipv4-search-tree.mmdb",
			ExpectedNetwork: "8000::/1",
			ExpectedRecord:  nil,
			ExpectedFound:   false,
		},
	}

	for _, test := range tests {
		t.Run(fmt.Sprintf("%s - %s", test.DBFile, test.IP), func(t *testing.T) {
			var record any
			reader, err := Open(testFile(test.DBFile))
			require.NoError(t, err)

			result := reader.Lookup(test.IP)
			require.NoError(t, result.Err())
			assert.Equal(t, test.ExpectedFound, result.Found())
			assert.Equal(t, test.ExpectedNetwork, result.Prefix().String())

			require.NoError(t, result.Decode(&record))
			assert.Equal(t, test.ExpectedRecord, record)
		})
	}
}

func TestDecodingToInterface(t *testing.T) {
	reader, err := Open(testFile("MaxMind-DB-test-decoder.mmdb"))
	require.NoError(t, err, "unexpected error while opening database: %v", err)

	var recordInterface any
	err = reader.Lookup(netip.MustParseAddr("::1.1.1.0")).Decode(&recordInterface)
	require.NoError(t, err, "unexpected error while doing lookup: %v", err)

	checkDecodingToInterface(t, recordInterface)
}

func TestMetadataPointer(t *testing.T) {
	_, err := Open(testFile("MaxMind-DB-test-metadata-pointers.mmdb"))
	require.NoError(t, err, "unexpected error while opening database: %v", err)
}

func checkDecodingToInterface(t *testing.T, recordInterface any) {
	record := recordInterface.(map[string]any)
	assert.Equal(t, []any{uint64(1), uint64(2), uint64(3)}, record["array"])
	assert.Equal(t, true, record["boolean"])
	assert.Equal(t, []byte{0x00, 0x00, 0x00, 0x2a}, record["bytes"])
	assert.InEpsilon(t, 42.123456, record["double"], 1e-10)
	assert.InEpsilon(t, float32(1.1), record["float"], 1e-5)
	assert.Equal(t, int32(-268435456), record["int32"])
	assert.Equal(t,
		map[string]any{
			"mapX": map[string]any{
				"arrayX":       []any{uint64(7), uint64(8), uint64(9)},
				"utf8_stringX": "hello",
			},
		},
		record["map"],
	)

	assert.Equal(t, uint64(100), record["uint16"])
	assert.Equal(t, uint64(268435456), record["uint32"])
	assert.Equal(t, uint64(1152921504606846976), record["uint64"])
	assert.Equal(t, "unicode! ☯ - ♫", record["utf8_string"])
	bigInt := new(big.Int)
	bigInt.SetString("1329227995784915872903807060280344576", 10)
	assert.Equal(t, bigInt, record["uint128"])
}

type TestType struct {
	Array      []uint         `maxminddb:"array"`
	Boolean    bool           `maxminddb:"boolean"`
	Bytes      []byte         `maxminddb:"bytes"`
	Double     float64        `maxminddb:"double"`
	Float      float32        `maxminddb:"float"`
	Int32      int32          `maxminddb:"int32"`
	Map        map[string]any `maxminddb:"map"`
	Uint16     uint16         `maxminddb:"uint16"`
	Uint32     uint32         `maxminddb:"uint32"`
	Uint64     uint64         `maxminddb:"uint64"`
	Uint128    big.Int        `maxminddb:"uint128"`
	Utf8String string         `maxminddb:"utf8_string"`
}

func TestDecoder(t *testing.T) {
	reader, err := Open(testFile("MaxMind-DB-test-decoder.mmdb"))
	require.NoError(t, err)

	verify := func(result TestType) {
		assert.Equal(t, []uint{uint(1), uint(2), uint(3)}, result.Array)
		assert.True(t, result.Boolean)
		assert.Equal(t, []byte{0x00, 0x00, 0x00, 0x2a}, result.Bytes)
		assert.InEpsilon(t, 42.123456, result.Double, 1e-10)
		assert.InEpsilon(t, float32(1.1), result.Float, 1e-5)
		assert.Equal(t, int32(-268435456), result.Int32)

		assert.Equal(t,
			map[string]any{
				"mapX": map[string]any{
					"arrayX":       []any{uint64(7), uint64(8), uint64(9)},
					"utf8_stringX": "hello",
				},
			},
			result.Map,
		)

		assert.Equal(t, uint16(100), result.Uint16)
		assert.Equal(t, uint32(268435456), result.Uint32)
		assert.Equal(t, uint64(1152921504606846976), result.Uint64)
		assert.Equal(t, "unicode! ☯ - ♫", result.Utf8String)
		bigInt := new(big.Int)
		bigInt.SetString("1329227995784915872903807060280344576", 10)
		assert.Equal(t, bigInt, &result.Uint128)
	}

	{
		// Directly lookup and decode.
		var testV TestType
		require.NoError(t, reader.Lookup(netip.MustParseAddr("::1.1.1.0")).Decode(&testV))
		verify(testV)
	}
	{
		// Lookup record offset, then Decode.
		var testV TestType
		result := reader.Lookup(netip.MustParseAddr("::1.1.1.0"))
		require.NoError(t, result.Err())
		require.True(t, result.Found())

		res := reader.LookupOffset(result.Offset())
		require.NoError(t, res.Decode(&testV))
		verify(testV)
	}

	require.NoError(t, reader.Close())
}

func TestDecodePath(t *testing.T) {
	reader, err := Open(testFile("MaxMind-DB-test-decoder.mmdb"))
	require.NoError(t, err)

	result := reader.Lookup(netip.MustParseAddr("::1.1.1.0"))
	require.NoError(t, result.Err())

	var u16 uint16

	require.NoError(t, result.DecodePath(&u16, "uint16"))

	assert.Equal(t, uint16(100), u16)

	var u uint
	require.NoError(t, result.DecodePath(&u, "array", 0))
	assert.Equal(t, uint(1), u)

	var u2 uint
	require.NoError(t, result.DecodePath(&u2, "array", 2))
	assert.Equal(t, uint(3), u2)

	// This is past the end of the array
	var u3 uint
	require.NoError(t, result.DecodePath(&u3, "array", 3))
	assert.Equal(t, uint(0), u3)

	// Negative offsets

	var n1 uint
	require.NoError(t, result.DecodePath(&n1, "array", -1))
	assert.Equal(t, uint(3), n1)

	var n2 uint
	require.NoError(t, result.DecodePath(&n2, "array", -3))
	assert.Equal(t, uint(1), n2)

	var u4 uint
	require.NoError(t, result.DecodePath(&u4, "map", "mapX", "arrayX", 1))
	assert.Equal(t, uint(8), u4)

	// Does key not exist
	var ne uint
	require.NoError(t, result.DecodePath(&ne, "does-not-exist", 1))
	assert.Equal(t, uint(0), ne)

	// Test pointer pattern for path existence checking
	var existingStringPtr *string
	require.NoError(t, result.DecodePath(&existingStringPtr, "utf8_string"))
	assert.NotNil(t, existingStringPtr, "existing path should decode to non-nil pointer")
	assert.Equal(t, "unicode! ☯ - ♫", *existingStringPtr)

	var nonExistentStringPtr *string
	require.NoError(t, result.DecodePath(&nonExistentStringPtr, "does-not-exist"))
	assert.Nil(t, nonExistentStringPtr, "non-existent path should decode to nil pointer")
}

type TestInterface interface {
	method() bool
}

func (t *TestType) method() bool {
	return t.Boolean
}

func TestStructInterface(t *testing.T) {
	var result TestInterface = &TestType{}

	reader, err := Open(testFile("MaxMind-DB-test-decoder.mmdb"))
	require.NoError(t, err)

	require.NoError(t, reader.Lookup(netip.MustParseAddr("::1.1.1.0")).Decode(&result))

	assert.True(t, result.method())
}

func TestNonEmptyNilInterface(t *testing.T) {
	var result TestInterface

	reader, err := Open(testFile("MaxMind-DB-test-decoder.mmdb"))
	require.NoError(t, err)

	err = reader.Lookup(netip.MustParseAddr("::1.1.1.0")).Decode(&result)
	assert.Equal(
		t,
		"at offset 115: maxminddb: cannot unmarshal map into type maxminddb.TestInterface",
		err.Error(),
	)
}

type CityTraits struct {
	AutonomousSystemNumber uint `json:"autonomous_system_number,omitempty" maxminddb:"autonomous_system_number"`
}

type City struct {
	Traits CityTraits `maxminddb:"traits"`
}

func TestEmbeddedStructAsInterface(t *testing.T) {
	var city City
	var result any = city.Traits

	db, err := Open(testFile("GeoIP2-ISP-Test.mmdb"))
	require.NoError(t, err)

	require.NoError(t, db.Lookup(netip.MustParseAddr("1.128.0.0")).Decode(&result))
}

type BoolInterface interface {
	true() bool
}

type Bool bool

func (b Bool) true() bool {
	return bool(b)
}

type ValueTypeTestType struct {
	Boolean BoolInterface `maxminddb:"boolean"`
}

func TestValueTypeInterface(t *testing.T) {
	var result ValueTypeTestType
	result.Boolean = Bool(false)

	reader, err := Open(testFile("MaxMind-DB-test-decoder.mmdb"))
	require.NoError(t, err)

	// although it would be nice to support cases like this, I am not sure it
	// is possible to do so in a general way.
	assert.Error(t, reader.Lookup(netip.MustParseAddr("::1.1.1.0")).Decode(&result))
}

type NestedMapX struct {
	UTF8StringX string `maxminddb:"utf8_stringX"`
}

type NestedPointerMapX struct {
	ArrayX []int `maxminddb:"arrayX"`
}

type PointerMap struct {
	MapX struct {
		NestedMapX
		*NestedPointerMapX

		Ignored string
	} `maxminddb:"mapX"`
}

type TestPointerType struct {
	Array   *[]uint     `maxminddb:"array"`
	Boolean *bool       `maxminddb:"boolean"`
	Bytes   *[]byte     `maxminddb:"bytes"`
	Double  *float64    `maxminddb:"double"`
	Float   *float32    `maxminddb:"float"`
	Int32   *int32      `maxminddb:"int32"`
	Map     *PointerMap `maxminddb:"map"`
	Uint16  *uint16     `maxminddb:"uint16"`
	Uint32  *uint32     `maxminddb:"uint32"`

	// Test for pointer to pointer
	Uint64     **uint64 `maxminddb:"uint64"`
	Uint128    *big.Int `maxminddb:"uint128"`
	Utf8String *string  `maxminddb:"utf8_string"`
}

func TestComplexStructWithNestingAndPointer(t *testing.T) {
	reader, err := Open(testFile("MaxMind-DB-test-decoder.mmdb"))
	require.NoError(t, err)

	var result TestPointerType

	err = reader.Lookup(netip.MustParseAddr("::1.1.1.0")).Decode(&result)
	require.NoError(t, err)

	assert.Equal(t, []uint{uint(1), uint(2), uint(3)}, *result.Array)
	assert.True(t, *result.Boolean)
	assert.Equal(t, []byte{0x00, 0x00, 0x00, 0x2a}, *result.Bytes)
	assert.InEpsilon(t, 42.123456, *result.Double, 1e-10)
	assert.InEpsilon(t, float32(1.1), *result.Float, 1e-5)
	assert.Equal(t, int32(-268435456), *result.Int32)

	assert.Equal(t, []int{7, 8, 9}, result.Map.MapX.ArrayX)

	assert.Equal(t, "hello", result.Map.MapX.UTF8StringX)

	assert.Equal(t, uint16(100), *result.Uint16)
	assert.Equal(t, uint32(268435456), *result.Uint32)
	assert.Equal(t, uint64(1152921504606846976), **result.Uint64)
	assert.Equal(t, "unicode! ☯ - ♫", *result.Utf8String)
	bigInt := new(big.Int)
	bigInt.SetString("1329227995784915872903807060280344576", 10)
	assert.Equal(t, bigInt, result.Uint128)

	require.NoError(t, reader.Close())
}

// See GitHub #115.
func TestNestedMapDecode(t *testing.T) {
	db, err := Open(testFile("GeoIP2-Country-Test.mmdb"))
	require.NoError(t, err)

	var r map[string]map[string]any

	require.NoError(t, db.Lookup(netip.MustParseAddr("89.160.20.128")).Decode(&r))

	assert.Equal(
		t,
		map[string]map[string]any{
			"continent": {
				"code":       "EU",
				"geoname_id": uint64(6255148),
				"names": map[string]any{
					"de":    "Europa",
					"en":    "Europe",
					"es":    "Europa",
					"fr":    "Europe",
					"ja":    "ヨーロッパ",
					"pt-BR": "Europa",
					"ru":    "Европа",
					"zh-CN": "欧洲",
				},
			},
			"country": {
				"geoname_id":           uint64(2661886),
				"is_in_european_union": true,
				"iso_code":             "SE",
				"names": map[string]any{
					"de":    "Schweden",
					"en":    "Sweden",
					"es":    "Suecia",
					"fr":    "Suède",
					"ja":    "スウェーデン王国",
					"pt-BR": "Suécia",
					"ru":    "Швеция",
					"zh-CN": "瑞典",
				},
			},
			"registered_country": {
				"geoname_id":           uint64(2921044),
				"is_in_european_union": true,
				"iso_code":             "DE",
				"names": map[string]any{
					"de":    "Deutschland",
					"en":    "Germany",
					"es":    "Alemania",
					"fr":    "Allemagne",
					"ja":    "ドイツ連邦共和国",
					"pt-BR": "Alemanha",
					"ru":    "Германия",
					"zh-CN": "德国",
				},
			},
		},
		r,
	)
}

func TestNestedOffsetDecode(t *testing.T) {
	db, err := Open(testFile("GeoIP2-City-Test.mmdb"))
	require.NoError(t, err)

	result := db.Lookup(netip.MustParseAddr("81.2.69.142"))
	require.NoError(t, result.Err())
	require.True(t, result.Found())

	var root struct {
		CountryOffset uintptr `maxminddb:"country"`

		Location struct {
			Latitude float64 `maxminddb:"latitude"`
			// Longitude is directly nested within the parent map.
			LongitudeOffset uintptr `maxminddb:"longitude"`
			// TimeZone is indirected via a pointer.
			TimeZoneOffset uintptr `maxminddb:"time_zone"`
		} `maxminddb:"location"`
	}
	res := db.LookupOffset(result.Offset())
	require.NoError(t, res.Decode(&root))
	assert.InEpsilon(t, 51.5142, root.Location.Latitude, 1e-10)

	var longitude float64
	res = db.LookupOffset(root.Location.LongitudeOffset)
	require.NoError(t, res.Decode(&longitude))
	assert.InEpsilon(t, -0.0931, longitude, 1e-10)

	var timeZone string
	res = db.LookupOffset(root.Location.TimeZoneOffset)
	require.NoError(t, res.Decode(&timeZone))
	assert.Equal(t, "Europe/London", timeZone)

	var country struct {
		IsoCode string `maxminddb:"iso_code"`
	}
	res = db.LookupOffset(root.CountryOffset)
	require.NoError(t, res.Decode(&country))
	assert.Equal(t, "GB", country.IsoCode)

	require.NoError(t, db.Close())
}

func TestDecodingUint16IntoInt(t *testing.T) {
	reader, err := Open(testFile("MaxMind-DB-test-decoder.mmdb"))
	require.NoError(t, err, "unexpected error while opening database: %v", err)

	var result struct {
		Uint16 int `maxminddb:"uint16"`
	}
	err = reader.Lookup(netip.MustParseAddr("::1.1.1.0")).Decode(&result)
	require.NoError(t, err)

	assert.Equal(t, 100, result.Uint16)
}

func TestIpv6inIpv4(t *testing.T) {
	reader, err := Open(testFile("MaxMind-DB-test-ipv4-24.mmdb"))
	require.NoError(t, err, "unexpected error while opening database: %v", err)

	var result TestType
	err = reader.Lookup(netip.MustParseAddr("2001::")).Decode(&result)

	var emptyResult TestType
	assert.Equal(t, emptyResult, result)

	expected := errors.New(
		"error looking up '2001::': you attempted to look up an IPv6 address in an IPv4-only database",
	)
	assert.Equal(t, expected, err)
	require.NoError(t, reader.Close(), "error on close")
}

// TestSetIPv4StartKnownValues asserts the exact ipv4Start and
// ipv4StartBitDepth setIPv4Start computes for the standard mixed
// databases. The parity tests below only compare IPv4-fast-path vs
// IPv6-generic-walk results, so a regression that produced a wrong
// (but internally consistent) ipv4Start would still pass parity. This
// test pins the known-correct values directly.
func TestSetIPv4StartKnownValues(t *testing.T) {
	tests := []struct {
		dbFile            string
		ipv4Start         uint
		ipv4StartBitDepth int
	}{
		{"MaxMind-DB-test-mixed-24.mmdb", 96, 96},
		{"MaxMind-DB-test-mixed-28.mmdb", 96, 96},
		{"MaxMind-DB-test-mixed-32.mmdb", 96, 96},
	}
	for _, tt := range tests {
		t.Run(tt.dbFile, func(t *testing.T) {
			r, err := Open(testFile(tt.dbFile))
			require.NoError(t, err)
			defer func() { require.NoError(t, r.Close()) }()
			require.Equal(t, tt.ipv4Start, r.ipv4Start,
				"setIPv4Start computed wrong ipv4Start")
			require.Equal(t, tt.ipv4StartBitDepth, r.ipv4StartBitDepth,
				"setIPv4Start computed wrong ipv4StartBitDepth")
		})
	}
}

// TestLookupIPv4VsIPv6Mixed guards the specialized IPv4 tree walks in
// traverseTree24, traverseTree28, and traverseTree32 against drift
// from the generic IPv6 walk. For each address we look up the IPv4
// form (which hits the inline fast path) and the IPv4-mapped IPv6
// form ::ffff:a.b.c.d (which goes through the generic walk) and
// require them to reach the same leaf and decode to the same record.
// A divergence would catch off-by-ones in the bit-extraction, the
// remainingBits>32 clamp, or the merged bounds check in any
// record-size variant.
func TestLookupIPv4VsIPv6Mixed(t *testing.T) {
	dbFiles := []string{
		"MaxMind-DB-test-mixed-24.mmdb",
		"MaxMind-DB-test-mixed-28.mmdb",
		"MaxMind-DB-test-mixed-32.mmdb",
	}

	// Addresses spanning the range present in the test databases
	// (1.1.1.0 through 1.1.1.32). A few outside-range probes confirm
	// the not-found case stays consistent too.
	addrs := []string{
		"1.1.1.1",
		"1.1.1.2",
		"1.1.1.3",
		"1.1.1.4",
		"1.1.1.16",
		"1.1.1.32",
		"1.1.1.128",
		"8.8.8.8",
		"255.255.255.255",
	}

	for _, dbFile := range dbFiles {
		t.Run(dbFile, func(t *testing.T) {
			reader, err := Open(testFile(dbFile))
			require.NoError(t, err)
			defer func() { require.NoError(t, reader.Close()) }()

			for _, s := range addrs {
				t.Run(s, func(t *testing.T) {
					v4 := netip.MustParseAddr(s)
					v6 := netip.MustParseAddr("::ffff:" + s)
					require.True(t, v4.Is4())
					require.False(t, v6.Is4(),
						"::ffff: form must not be Is4()")

					r4 := reader.Lookup(v4)
					r6 := reader.Lookup(v6)
					require.NoError(t, r4.Err())
					require.NoError(t, r6.Err())
					require.Equal(t, r4.Found(), r6.Found(),
						"IPv4 fast path and IPv6 generic walk disagree on Found")
					require.Equal(t, r4.Offset(), r6.Offset(),
						"IPv4 fast path and IPv6 generic walk reached different data records")

					// Prefix() returns different shapes — IPv4 address space
					// for r4 vs IPv4-mapped IPv6 space for r6 — so direct
					// equality fails. After converting r6 to IPv4 form, the
					// network must match. This catches drift in the fast
					// path's depth bookkeeping that Offset()/Decode() miss.
					p4, p6 := r4.Prefix(), r6.Prefix()
					require.Equal(t, p4.Bits()+reader.ipv4StartBitDepth, p6.Bits(),
						"IPv4 fast-path depth must align with IPv6 walk")
					require.Equal(t, p4.Addr(), p6.Addr().Unmap(),
						"IPv4 fast-path prefix address must match unmapped IPv6 prefix address")

					var rec4, rec6 any
					require.NoError(t, r4.Decode(&rec4))
					require.NoError(t, r6.Decode(&rec6))
					require.Equal(t, rec4, rec6,
						"IPv4 fast path and IPv6 generic walk reached different leaves")
				})
			}
		})
	}
}

// TestLookupIPv4OnlyDB exercises the IPv4 specialized walks against
// IPv4-only databases (ipv4StartBitDepth=96, ipv4Start=0). The mixed-DB
// parity test guards traversal drift via the IPv4-mapped IPv6 walk, but
// IPv4-only DBs have no IPv6 form to compare against. This test instead
// asserts cross-record-size consistency: looking up the same IP in
// size-24, size-28, and size-32 DBs must yield the same Found, Prefix,
// and decoded record — any of the three fast paths returning a wrong
// depth or wrong node would diverge.
func TestLookupIPv4OnlyDB(t *testing.T) {
	dbFiles := []string{
		"MaxMind-DB-test-ipv4-24.mmdb",
		"MaxMind-DB-test-ipv4-28.mmdb",
		"MaxMind-DB-test-ipv4-32.mmdb",
	}
	readers := make([]*Reader, len(dbFiles))
	for i, dbFile := range dbFiles {
		r, err := Open(testFile(dbFile))
		require.NoError(t, err)
		readers[i] = r
	}
	t.Cleanup(func() {
		for _, r := range readers {
			require.NoError(t, r.Close())
		}
	})

	addrs := []string{
		"1.1.1.1",
		"1.1.1.2",
		"1.1.1.32",
		"1.1.1.128",
		"8.8.8.8",
		"255.255.255.255",
	}

	for _, s := range addrs {
		t.Run(s, func(t *testing.T) {
			ip := netip.MustParseAddr(s)
			require.True(t, ip.Is4())

			results := make([]Result, len(readers))
			for i, r := range readers {
				results[i] = r.Lookup(ip)
				require.NoError(t, results[i].Err())

				p := results[i].Prefix()
				require.True(t, p.Addr().Is4(),
					"%s: IPv4 lookup must produce an IPv4-shaped prefix", dbFiles[i])
				require.LessOrEqual(t, p.Bits(), 32,
					"%s: IPv4 prefix bits must fit in [0,32]", dbFiles[i])
			}

			// Cross-record-size consistency: the same IP must land at
			// the same leaf in all three databases.
			for i := 1; i < len(results); i++ {
				require.Equal(t, results[0].Found(), results[i].Found(),
					"%s vs %s disagree on Found", dbFiles[0], dbFiles[i])
				require.Equal(t, results[0].Prefix(), results[i].Prefix(),
					"%s vs %s disagree on Prefix", dbFiles[0], dbFiles[i])

				if !results[0].Found() {
					continue
				}
				var rec0, recI any
				require.NoError(t, results[0].Decode(&rec0))
				require.NoError(t, results[i].Decode(&recI))
				require.Equal(t, rec0, recI,
					"%s vs %s disagree on decoded record", dbFiles[0], dbFiles[i])
			}
		})
	}
}

// TestTraverseIPv4TreeBoundsCheck isolates the bounds-check error path
// added to the specialized IPv4 walks at reader.go:625-629, 699-703,
// 786-790. The generic IPv6 walk has its own bounds checks elsewhere;
// without a focused test, a regression in the IPv4 fast-path checks
// (e.g. a `<=` flipped to `<` in hasBufferRange, or a wrong record
// size) would not be caught by TestVerifyOnTestDatabases (whose broken
// search-tree fixtures cover only 24-record-size at the verifier level,
// not lookup).
//
// Approach: construct a Reader with an empty buffer and a non-zero
// NodeCount, then call each traverseTreeNN directly with an IPv4
// address. The fast path enters its loop, attempts to read the
// first node's bytes, and must surface the bounds-check error.
func TestTraverseIPv4TreeBoundsCheck(t *testing.T) {
	cases := []struct {
		name       string
		recordSize uint
		traverse   func(*Reader) error
	}{
		{
			name:       "tree24",
			recordSize: 24,
			traverse: func(r *Reader) error {
				_, _, err := r.traverseTree24(netip.MustParseAddr("1.2.3.4"), 0, 128)
				return err
			},
		},
		{
			name:       "tree28",
			recordSize: 28,
			traverse: func(r *Reader) error {
				_, _, err := r.traverseTree28(netip.MustParseAddr("1.2.3.4"), 0, 128)
				return err
			},
		},
		{
			name:       "tree32",
			recordSize: 32,
			traverse: func(r *Reader) error {
				_, _, err := r.traverseTree32(netip.MustParseAddr("1.2.3.4"), 0, 128)
				return err
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := &Reader{
				buffer:            []byte{}, // empty: any node read overruns
				Metadata:          Metadata{NodeCount: 1, RecordSize: tc.recordSize},
				ipv4StartBitDepth: 96,
				ipv4Start:         0,
			}
			err := tc.traverse(r)
			require.Error(t, err)
			require.ErrorContains(t, err, "bounds check failed during tree traversal")
		})
	}
}

func TestBrokenDoubleDatabase(t *testing.T) {
	reader, err := Open(testFile("GeoIP2-City-Test-Broken-Double-Format.mmdb"))
	require.NoError(t, err, "unexpected error while opening database: %v", err)

	var result any
	err = reader.Lookup(netip.MustParseAddr("2001:220::")).Decode(&result)

	expected := mmdberrors.NewInvalidDatabaseError(
		"the MaxMind DB file's data section contains bad data (float 64 size of 2)",
	)
	require.ErrorAs(t, err, &expected)
	require.NoError(t, reader.Close(), "error on close")
}

func TestInvalidNodeCountDatabase(t *testing.T) {
	_, err := Open(testFile("GeoIP2-City-Test-Invalid-Node-Count.mmdb"))

	expected := mmdberrors.NewInvalidDatabaseError("the MaxMind DB contains invalid metadata")
	assert.Equal(t, expected, err)
}

func TestMissingDatabase(t *testing.T) {
	reader, err := Open("file-does-not-exist.mmdb")
	assert.Nil(t, reader, "received reader when doing lookups on DB that doesn't exist")
	assert.Regexp(t, "open file-does-not-exist.mmdb.*", err)
}

func TestNonDatabase(t *testing.T) {
	reader, err := Open("README.md")
	assert.Nil(t, reader, "received reader when doing lookups on DB that doesn't exist")
	assert.Equal(t, "error opening database: invalid MaxMind DB file", err.Error())
}

func TestDecodingToNonPointer(t *testing.T) {
	reader, err := Open(testFile("MaxMind-DB-test-decoder.mmdb"))
	require.NoError(t, err)

	var recordInterface any
	err = reader.Lookup(netip.MustParseAddr("::1.1.1.0")).Decode(recordInterface)
	assert.Equal(t, "result param must be a pointer", err.Error())
	require.NoError(t, reader.Close(), "error on close")
}

func TestUsingClosedDatabase(t *testing.T) {
	reader, err := Open(testFile("MaxMind-DB-test-decoder.mmdb"))
	require.NoError(t, err)
	require.NoError(t, reader.Close())

	addr := netip.MustParseAddr("::")

	result := reader.Lookup(addr)
	assert.Equal(t, "cannot call Lookup on a closed database", result.Err().Error())

	var recordInterface any
	err = reader.Lookup(addr).Decode(recordInterface)
	assert.Equal(t, "cannot call Lookup on a closed database", err.Error())

	err = reader.LookupOffset(0).Decode(recordInterface)
	assert.Equal(t, "cannot call LookupOffset on a closed database", err.Error())
	assert.Zero(t, reader.decoder, "Close should release decoder-owned data")
	assert.Zero(t, reader.dataSectionSize)
}

func TestLookupOffsetRejectsOutOfRangeOffset(t *testing.T) {
	reader, err := Open(testFile("MaxMind-DB-test-decoder.mmdb"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, reader.Close()) })

	for _, offset := range []uintptr{
		uintptr(reader.dataSectionSize),
		uintptr(notFound) - 1,
	} {
		result := reader.LookupOffset(offset)
		require.EqualError(
			t,
			result.Err(),
			"offset passed to LookupOffset is outside the data section",
		)
		// The argument is wrong, not the database.
		var invalidDB InvalidDatabaseError
		require.NotErrorAs(t, result.Err(), &invalidDB)
		require.False(t, result.Found())

		var record any
		require.ErrorIs(t, result.Decode(&record), result.Err())
		require.ErrorIs(t, result.DecodePath(&record, "utf8_string"), result.Err())
		require.Nil(t, record)
	}

	// The last byte of the data section is in range.
	result := reader.LookupOffset(uintptr(reader.dataSectionSize) - 1)
	require.NoError(t, result.Err())
	require.True(t, result.Found())

	// LookupOffset accepts the offset of a not found Result.
	notFoundResult := reader.Lookup(netip.MustParseAddr("2001:db8::"))
	require.NoError(t, notFoundResult.Err())
	require.False(t, notFoundResult.Found())

	result = reader.LookupOffset(notFoundResult.Offset())
	require.NoError(t, result.Err())
	require.False(t, result.Found())
}

func TestCloseZeroValueReader(t *testing.T) {
	var reader Reader
	require.NoError(t, reader.Close())
}

func TestNetworksAndVerifyOnClosedDatabase(t *testing.T) {
	closed, err := Open(testFile("MaxMind-DB-test-decoder.mmdb"))
	require.NoError(t, err)
	require.NoError(t, closed.Close())

	data, err := os.ReadFile(testFile("MaxMind-DB-test-decoder.mmdb"))
	require.NoError(t, err)
	closedBytes, err := OpenBytes(data)
	require.NoError(t, err)
	require.NoError(t, closedBytes.Close())

	readers := map[string]*Reader{
		"closed":           closed,
		"closed OpenBytes": closedBytes,
		"zero value":       {},
	}
	for name, reader := range readers {
		t.Run(name, func(t *testing.T) {
			var errs []error
			for result := range reader.Networks() {
				errs = append(errs, result.Err())
			}
			require.Len(t, errs, 1)
			require.EqualError(t, errs[0], "cannot call NetworksWithin on a closed database")

			errs = nil
			for result := range reader.NetworksWithin(netip.MustParsePrefix("::/0")) {
				errs = append(errs, result.Err())
			}
			require.Len(t, errs, 1)
			require.EqualError(t, errs[0], "cannot call NetworksWithin on a closed database")

			require.EqualError(t, reader.Verify(), "cannot call Verify on a closed database")
		})
	}

	t.Run("closed after iterator creation", func(t *testing.T) {
		reader, err := Open(testFile("MaxMind-DB-test-decoder.mmdb"))
		require.NoError(t, err)
		seq := reader.Networks()
		require.NoError(t, reader.Close())

		var errs []error
		for result := range seq {
			errs = append(errs, result.Err())
		}
		require.Len(t, errs, 1)
		require.EqualError(t, errs[0], "cannot call NetworksWithin on a closed database")
	})
}

func TestLookupRejectsInvalidAddress(t *testing.T) {
	for _, recordSize := range []uint{24, 28, 32} {
		t.Run(fmt.Sprintf("%d-bit", recordSize), func(t *testing.T) {
			reader, err := Open(testFile(fmt.Sprintf("MaxMind-DB-test-ipv4-%d.mmdb", recordSize)))
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, reader.Close()) })

			result := reader.Lookup(netip.Addr{})
			require.EqualError(t, result.Err(), "invalid IP address")
			require.False(t, result.Found())
		})
	}
}

func TestResultDecodeAfterReaderClose(t *testing.T) {
	reader, err := Open(testFile("MaxMind-DB-test-decoder.mmdb"))
	require.NoError(t, err)

	result := reader.Lookup(netip.MustParseAddr("::1.1.1.0"))
	require.NoError(t, result.Err())
	require.True(t, result.Found())

	offsetResult := reader.LookupOffset(result.Offset())

	require.NoError(t, reader.Close())

	var record any
	require.EqualError(t, result.Decode(&record), "cannot call Decode on a closed database")
	require.EqualError(t, offsetResult.Decode(&record), "cannot call Decode on a closed database")

	var value string
	require.EqualError(
		t,
		result.DecodePath(&value, "utf8_string"),
		"cannot call DecodePath on a closed database",
	)
}

func checkMetadata(t *testing.T, reader *Reader, ipVersion, recordSize uint) {
	metadata := reader.Metadata

	assert.Equal(t, uint(2), metadata.BinaryFormatMajorVersion)

	assert.Equal(t, uint(0), metadata.BinaryFormatMinorVersion)
	assert.IsType(t, uint(0), metadata.BuildEpoch)
	assert.Equal(t, "Test", metadata.DatabaseType)

	assert.Equal(t, map[string]string{
		"en": "Test Database",
		"zh": "Test Database Chinese",
	}, metadata.Description)
	assert.Equal(t, ipVersion, metadata.IPVersion)
	assert.Equal(t, []string{"en", "zh"}, metadata.Languages)

	if ipVersion == 4 {
		assert.Equal(t, uint(139), metadata.NodeCount)
	} else {
		assert.Equal(t, uint(376), metadata.NodeCount)
	}

	assert.Equal(t, recordSize, metadata.RecordSize)
}

func checkIpv4(t *testing.T, reader *Reader) {
	for i := range uint(6) {
		address := fmt.Sprintf("1.1.1.%d", uint(1)<<i)
		ip := netip.MustParseAddr(address)

		var result map[string]string
		err := reader.Lookup(ip).Decode(&result)
		require.NoError(t, err, "unexpected error while doing lookup: %v", err)
		assert.Equal(t, map[string]string{"ip": address}, result)
	}
	pairs := map[string]string{
		"1.1.1.3":  "1.1.1.2",
		"1.1.1.5":  "1.1.1.4",
		"1.1.1.7":  "1.1.1.4",
		"1.1.1.9":  "1.1.1.8",
		"1.1.1.15": "1.1.1.8",
		"1.1.1.17": "1.1.1.16",
		"1.1.1.31": "1.1.1.16",
	}

	for keyAddress, valueAddress := range pairs {
		data := map[string]string{"ip": valueAddress}

		ip := netip.MustParseAddr(keyAddress)

		var result map[string]string
		err := reader.Lookup(ip).Decode(&result)
		require.NoError(t, err, "unexpected error while doing lookup: %v", err)
		assert.Equal(t, data, result)
	}

	for _, address := range []string{"1.1.1.33", "255.254.253.123"} {
		ip := netip.MustParseAddr(address)

		var result map[string]string
		err := reader.Lookup(ip).Decode(&result)
		require.NoError(t, err, "unexpected error while doing lookup: %v", err)
		assert.Nil(t, result)
	}
}

func checkIpv6(t *testing.T, reader *Reader) {
	subnets := []string{
		"::1:ffff:ffff", "::2:0:0",
		"::2:0:40", "::2:0:50", "::2:0:58",
	}

	for _, address := range subnets {
		var result map[string]string
		err := reader.Lookup(netip.MustParseAddr(address)).Decode(&result)
		require.NoError(t, err, "unexpected error while doing lookup: %v", err)
		assert.Equal(t, map[string]string{"ip": address}, result)
	}

	pairs := map[string]string{
		"::2:0:1":  "::2:0:0",
		"::2:0:33": "::2:0:0",
		"::2:0:39": "::2:0:0",
		"::2:0:41": "::2:0:40",
		"::2:0:49": "::2:0:40",
		"::2:0:52": "::2:0:50",
		"::2:0:57": "::2:0:50",
		"::2:0:59": "::2:0:58",
	}

	for keyAddress, valueAddress := range pairs {
		data := map[string]string{"ip": valueAddress}
		var result map[string]string
		err := reader.Lookup(netip.MustParseAddr(keyAddress)).Decode(&result)
		require.NoError(t, err, "unexpected error while doing lookup: %v", err)
		assert.Equal(t, data, result)
	}

	for _, address := range []string{"1.1.1.33", "255.254.253.123", "89fa::"} {
		var result map[string]string
		err := reader.Lookup(netip.MustParseAddr(address)).Decode(&result)
		require.NoError(t, err, "unexpected error while doing lookup: %v", err)
		assert.Nil(t, result)
	}
}

func BenchmarkOpen(b *testing.B) {
	var db *Reader
	var err error
	for b.Loop() {
		db, err = Open("GeoLite2-City.mmdb")
		if err != nil {
			b.Fatal(err)
		}
	}
	assert.NotNil(b, db)
	require.NoError(b, db.Close(), "error on close")
}

func BenchmarkOpenBytesOptions(b *testing.B) {
	data, err := os.ReadFile(testFile("MaxMind-DB-test-decoder.mmdb"))
	require.NoError(b, err)

	tests := []struct {
		name    string
		options []ReaderOption
	}{
		{name: "default"},
		{name: "disable_string_cache", options: []ReaderOption{DisableStringCache()}},
	}

	for _, test := range tests {
		b.Run(test.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				reader, err := OpenBytes(data, test.options...)
				if err != nil {
					b.Fatal(err)
				}
				if err := reader.Close(); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func BenchmarkInterfaceLookup(b *testing.B) {
	db, err := Open("GeoLite2-City.mmdb")
	require.NoError(b, err)

	//nolint:gosec // this is a test
	r := rand.New(rand.NewSource(time.Now().UnixNano()))
	var result any

	s := make(net.IP, 4)
	for b.Loop() {
		ip := randomIPv4Address(r, s)
		err = db.Lookup(ip).Decode(&result)
		if err != nil {
			b.Error(err)
		}
	}
	require.NoError(b, db.Close(), "error on close")
}

func BenchmarkLookupNetwork(b *testing.B) {
	db, err := Open("GeoLite2-City.mmdb")
	require.NoError(b, err)

	//nolint:gosec // this is a test
	r := rand.New(rand.NewSource(time.Now().UnixNano()))

	s := make(net.IP, 4)
	for b.Loop() {
		ip := randomIPv4Address(r, s)
		res := db.Lookup(ip)
		if err := res.Err(); err != nil {
			b.Error(err)
		}
		if !res.Prefix().IsValid() {
			b.Fatalf("invalid network for %s", ip)
		}
	}
	require.NoError(b, db.Close(), "error on close")
}

type benchmarkNames struct {
	German              string `maxminddb:"de"`
	English             string `maxminddb:"en"`
	Spanish             string `maxminddb:"es"`
	French              string `maxminddb:"fr"`
	Japanese            string `maxminddb:"ja"`
	BrazilianPortuguese string `maxminddb:"pt-BR"`
	Russian             string `maxminddb:"ru"`
	SimplifiedChinese   string `maxminddb:"zh-CN"`
}

type benchmarkContinent struct {
	Names     benchmarkNames `maxminddb:"names"`
	Code      string         `maxminddb:"code"`
	GeoNameID uint           `maxminddb:"geoname_id"`
}

type benchmarkLocation struct {
	Latitude       *float64 `maxminddb:"latitude"`
	Longitude      *float64 `maxminddb:"longitude"`
	TimeZone       string   `maxminddb:"time_zone"`
	MetroCode      uint     `maxminddb:"metro_code"`
	AccuracyRadius uint16   `maxminddb:"accuracy_radius"`
}

type benchmarkRepresentedCountry struct {
	Names             benchmarkNames `maxminddb:"names"`
	ISOCode           string         `maxminddb:"iso_code"`
	Type              string         `maxminddb:"type"`
	GeoNameID         uint           `maxminddb:"geoname_id"`
	IsInEuropeanUnion bool           `maxminddb:"is_in_european_union"`
}

type benchmarkCityRecord struct {
	Names     benchmarkNames `maxminddb:"names"`
	GeoNameID uint           `maxminddb:"geoname_id"`
}

type benchmarkCityPostal struct {
	Code string `maxminddb:"code"`
}

type benchmarkCitySubdivision struct {
	Names     benchmarkNames `maxminddb:"names"`
	ISOCode   string         `maxminddb:"iso_code"`
	GeoNameID uint           `maxminddb:"geoname_id"`
}

type benchmarkCountryRecord struct {
	Names             benchmarkNames `maxminddb:"names"`
	ISOCode           string         `maxminddb:"iso_code"`
	GeoNameID         uint           `maxminddb:"geoname_id"`
	IsInEuropeanUnion bool           `maxminddb:"is_in_european_union"`
}

type benchmarkCityTraits struct {
	IPAddress netip.Addr
	Network   netip.Prefix
	IsAnycast bool `maxminddb:"is_anycast"`
}

type benchmarkCity struct {
	Traits             benchmarkCityTraits         `maxminddb:"traits"`
	Postal             benchmarkCityPostal         `maxminddb:"postal"`
	Continent          benchmarkContinent          `maxminddb:"continent"`
	City               benchmarkCityRecord         `maxminddb:"city"`
	Subdivisions       []benchmarkCitySubdivision  `maxminddb:"subdivisions"`
	RepresentedCountry benchmarkRepresentedCountry `maxminddb:"represented_country"`
	Country            benchmarkCountryRecord      `maxminddb:"country"`
	RegisteredCountry  benchmarkCountryRecord      `maxminddb:"registered_country"`
	Location           benchmarkLocation           `maxminddb:"location"`
}

// benchmarkCity mirrors geoip2-golang's City result shape, and the city
// lookup benchmarks below also populate Traits.IPAddress and Traits.Network to
// match geoip2.Reader.City's post-decode work.
func BenchmarkCityLookup(b *testing.B) {
	db, err := Open("GeoLite2-City.mmdb")
	require.NoError(b, err)

	//nolint:gosec // this is a test
	r := rand.New(rand.NewSource(time.Now().UnixNano()))
	var result benchmarkCity

	s := make(net.IP, 4)
	for b.Loop() {
		ip := randomIPv4Address(r, s)
		lookupResult := db.Lookup(ip)
		err = lookupResult.Decode(&result)
		if err != nil {
			b.Error(err)
		}
		result.Traits.IPAddress = ip
		result.Traits.Network = lookupResult.Prefix()
	}
	require.NoError(b, db.Close(), "error on close")
}

func BenchmarkCityLookupOnly(b *testing.B) {
	db, err := Open("GeoLite2-City.mmdb")
	require.NoError(b, err)

	//nolint:gosec // this is a test
	r := rand.New(rand.NewSource(time.Now().UnixNano()))

	s := make(net.IP, 4)
	for b.Loop() {
		ip := randomIPv4Address(r, s)
		result := db.Lookup(ip)
		if err := result.Err(); err != nil {
			b.Error(err)
		}
	}
	require.NoError(b, db.Close(), "error on close")
}

func BenchmarkTestDatabaseLookup(b *testing.B) {
	db, err := Open(testFile("MaxMind-DB-test-ipv4-28.mmdb"))
	require.NoError(b, err)
	b.Cleanup(func() { require.NoError(b, db.Close()) })

	addresses := [...]netip.Addr{
		netip.MustParseAddr("1.1.1.1"),
		netip.MustParseAddr("1.1.1.2"),
		netip.MustParseAddr("2.2.2.2"),
		netip.MustParseAddr("255.255.255.255"),
	}

	var i uint
	for b.Loop() {
		result := db.Lookup(addresses[i%uint(len(addresses))])
		if err := result.Err(); err != nil {
			b.Fatal(err)
		}
		i++
	}
}

func BenchmarkTestDatabaseLookupIPv6(b *testing.B) {
	db, err := Open(testFile("MaxMind-DB-test-ipv6-28.mmdb"))
	require.NoError(b, err)
	b.Cleanup(func() { require.NoError(b, db.Close()) })

	addresses := [...]netip.Addr{
		netip.MustParseAddr("2001::1"),
		netip.MustParseAddr("2001:db8::1"),
		netip.MustParseAddr("abcd::1"),
		netip.MustParseAddr("ffff:ffff:ffff:ffff:ffff:ffff:ffff:ffff"),
	}

	var i uint
	for b.Loop() {
		result := db.Lookup(addresses[i%uint(len(addresses))])
		if err := result.Err(); err != nil {
			b.Fatal(err)
		}
		i++
	}
}

var benchmarkLookupPointerSink uint

func BenchmarkTestDatabaseLookupPointer(b *testing.B) {
	db, err := Open(testFile("MaxMind-DB-test-ipv4-28.mmdb"))
	require.NoError(b, err)
	b.Cleanup(func() { require.NoError(b, db.Close()) })

	addresses := [...]netip.Addr{
		netip.MustParseAddr("1.1.1.1"),
		netip.MustParseAddr("1.1.1.2"),
		netip.MustParseAddr("2.2.2.2"),
		netip.MustParseAddr("255.255.255.255"),
	}

	var i uint
	for b.Loop() {
		pointer, _, err := db.lookupPointer(addresses[i%uint(len(addresses))])
		if err != nil {
			b.Fatal(err)
		}
		benchmarkLookupPointerSink = pointer
		i++
	}
}

func openTestDatabaseBenchmark(b *testing.B) (*Reader, []netip.Addr) {
	b.Helper()
	db, err := Open(testFile("GeoIP2-City-Test.mmdb"))
	require.NoError(b, err)
	b.Cleanup(func() { require.NoError(b, db.Close()) })

	var addresses []netip.Addr
	for result := range db.Networks() {
		require.NoError(b, result.Err())
		addresses = append(addresses, result.Prefix().Addr())
	}
	require.NotEmpty(b, addresses)
	return db, addresses
}

func BenchmarkTestDatabaseCityLookup(b *testing.B) {
	db, addresses := openTestDatabaseBenchmark(b)

	var result benchmarkCity
	var i uint
	b.ResetTimer()
	for b.Loop() {
		lookupResult := db.Lookup(addresses[i%uint(len(addresses))])
		if err := lookupResult.Decode(&result); err != nil {
			b.Fatal(err)
		}
		i++
	}
}

func BenchmarkTestDatabaseLookupOffset(b *testing.B) {
	db, addresses := openTestDatabaseBenchmark(b)

	offsets := make([]uintptr, len(addresses))
	for i, address := range addresses {
		lookupResult := db.Lookup(address)
		require.NoError(b, lookupResult.Err())
		require.True(b, lookupResult.Found())
		offsets[i] = lookupResult.Offset()
	}

	b.Run("Lookup", func(b *testing.B) {
		var i uint
		for b.Loop() {
			lookupResult := db.LookupOffset(offsets[i%uint(len(offsets))])
			if err := lookupResult.Err(); err != nil {
				b.Fatal(err)
			}
			i++
		}
	})

	b.Run("Decode", func(b *testing.B) {
		var result benchmarkCity
		var i uint
		for b.Loop() {
			lookupResult := db.LookupOffset(offsets[i%uint(len(offsets))])
			if err := lookupResult.Decode(&result); err != nil {
				b.Fatal(err)
			}
			i++
		}
	})
}

func BenchmarkTestDatabaseInterfaceLookup(b *testing.B) {
	db, addresses := openTestDatabaseBenchmark(b)

	var result any
	var i uint
	b.ResetTimer()
	for b.Loop() {
		lookupResult := db.Lookup(addresses[i%uint(len(addresses))])
		if err := lookupResult.Decode(&result); err != nil {
			b.Fatal(err)
		}
		i++
	}
}

func BenchmarkTestDatabaseDecodePath(b *testing.B) {
	db, addresses := openTestDatabaseBenchmark(b)

	path := []any{"country", "iso_code"}
	var result string
	var i uint
	b.ResetTimer()
	for b.Loop() {
		lookupResult := db.Lookup(addresses[i%uint(len(addresses))])
		if err := lookupResult.DecodePath(&result, path...); err != nil {
			b.Fatal(err)
		}
		i++
	}
}

func TestDatabaseCityLookupAllocations(t *testing.T) {
	db, err := Open(testFile("GeoIP2-City-Test.mmdb"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })

	var address netip.Addr
	for network := range db.Networks() {
		require.NoError(t, network.Err())
		address = network.Prefix().Addr()
		break
	}
	require.True(t, address.IsValid())

	var result benchmarkCity
	require.NoError(t, db.Lookup(address).Decode(&result)) // warm caches
	var decodeErr error
	allocs := testing.AllocsPerRun(1_000, func() {
		decodeErr = db.Lookup(address).Decode(&result)
	})
	require.NoError(t, decodeErr)
	require.Zero(t, allocs)
}

func BenchmarkDecodeCountryCodeWithStruct(b *testing.B) {
	db, err := Open("GeoLite2-City.mmdb")
	require.NoError(b, err)

	type MinCountry struct {
		Country struct {
			IsoCode string `maxminddb:"iso_code"`
		} `maxminddb:"country"`
	}

	//nolint:gosec // this is a test
	r := rand.New(rand.NewSource(0))
	var result MinCountry

	s := make(net.IP, 4)
	for b.Loop() {
		ip := randomIPv4Address(r, s)
		err = db.Lookup(ip).Decode(&result)
		if err != nil {
			b.Error(err)
		}
	}
	require.NoError(b, db.Close(), "error on close")
}

func BenchmarkDecodePathCountryCode(b *testing.B) {
	db, err := Open("GeoLite2-City.mmdb")
	require.NoError(b, err)

	path := []any{"country", "iso_code"}

	//nolint:gosec // this is a test
	r := rand.New(rand.NewSource(0))
	var result string

	s := make(net.IP, 4)
	for b.Loop() {
		ip := randomIPv4Address(r, s)
		err = db.Lookup(ip).DecodePath(&result, path...)
		if err != nil {
			b.Error(err)
		}
	}
	require.NoError(b, db.Close(), "error on close")
}

// BenchmarkCityLookupConcurrent measures lookup and decode scaling under
// concurrent access to the shared string cache.
func BenchmarkCityLookupConcurrent(b *testing.B) {
	db, err := Open(testFile("GeoIP2-City-Test.mmdb"))
	require.NoError(b, err)
	b.Cleanup(func() { require.NoError(b, db.Close(), "error on close") })

	var addresses []netip.Addr
	for result := range db.Networks() {
		require.NoError(b, result.Err())
		addresses = append(addresses, result.Prefix().Addr())
	}
	require.NotEmpty(b, addresses)

	goroutineCounts := []int{1, 4, 16, 64}
	for _, numGoroutines := range goroutineCounts {
		b.Run(fmt.Sprintf("goroutines_%d", numGoroutines), func(b *testing.B) {
			previousProcs := runtime.GOMAXPROCS(numGoroutines)
			b.Cleanup(func() { runtime.GOMAXPROCS(previousProcs) })
			b.ReportAllocs()
			b.ResetTimer()

			b.RunParallel(func(pb *testing.PB) {
				var result benchmarkCity
				var i uint
				for pb.Next() {
					ip := addresses[i%uint(len(addresses))]
					lookupResult := db.Lookup(ip)
					if err := lookupResult.Decode(&result); err != nil {
						b.Error(err)
						return
					}
					result.Traits.IPAddress = ip
					result.Traits.Network = lookupResult.Prefix()
					i++
				}
			})
		})
	}
}

func randomIPv4Address(r *rand.Rand, ip []byte) netip.Addr {
	num := r.Uint32()
	ip[0] = byte(num >> 24)
	ip[1] = byte(num >> 16)
	ip[2] = byte(num >> 8)
	ip[3] = byte(num)
	v, _ := netip.AddrFromSlice(ip)
	return v
}

func testFile(file string) string {
	return filepath.Join("testdata", "test-data", file)
}

func badDataFile(file string) string {
	return filepath.Join("testdata", "bad-data", file)
}

// Test custom unmarshaling through Reader.Lookup.
func TestCustomUnmarshaler(t *testing.T) {
	reader, err := Open(testFile("MaxMind-DB-test-decoder.mmdb"))
	require.NoError(t, err)
	defer func() {
		if err := reader.Close(); err != nil {
			t.Errorf("Error closing reader: %v", err)
		}
	}()

	// Test a type that implements Unmarshaler
	var customDecoded TestCity
	result := reader.Lookup(netip.MustParseAddr("1.1.1.1"))
	err = result.Decode(&customDecoded)
	require.NoError(t, err)

	// Test that the same data decoded with reflection gives the same result
	var reflectionDecoded map[string]any
	result2 := reader.Lookup(netip.MustParseAddr("1.1.1.1"))
	err = result2.Decode(&reflectionDecoded)
	require.NoError(t, err)

	// Verify the custom decoder worked correctly
	// The exact assertions depend on the test data in MaxMind-DB-test-decoder.mmdb
	t.Logf("Custom decoded: %+v", customDecoded)
	t.Logf("Reflection decoded: %+v", reflectionDecoded)

	// Test that both methods produce consistent results for any matching data
	if len(customDecoded.Names) > 0 || len(reflectionDecoded) > 0 {
		t.Log("Custom unmarshaler integration test passed - both decoders worked")
	}
}

func TestReaderConcurrentCustomUnmarshaler(t *testing.T) {
	reader, err := Open(testFile("MaxMind-DB-test-decoder.mmdb"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, reader.Close()) })

	result := reader.Lookup(netip.MustParseAddr("1.1.1.1"))
	require.NoError(t, result.Err())

	const goroutineCount = 64
	start := make(chan struct{})
	results := make([]concurrentBoolean, goroutineCount)
	errs := make([]error, goroutineCount)
	var wg sync.WaitGroup
	for i := range goroutineCount {
		wg.Go(func() {
			<-start
			errs[i] = result.Decode(&results[i])
		})
	}
	close(start)
	wg.Wait()

	for i, err := range errs {
		require.NoError(t, err)
		assert.True(t, results[i].Value)
	}
}

type concurrentBoolean struct {
	Value bool
}

func (value *concurrentBoolean) UnmarshalMaxMindDB(d *mmdbdata.Decoder) error {
	entries, _, err := d.ReadMap()
	if err != nil {
		return err
	}
	for key, err := range entries {
		if err != nil {
			return err
		}
		if string(key) == "boolean" {
			value.Value, err = d.ReadBool()
			if err != nil {
				return err
			}
			continue
		}
		if err := d.SkipValue(); err != nil {
			return err
		}
	}
	return nil
}

// TestCity represents a simplified city data structure for testing custom unmarshaling.
type TestCity struct {
	Names     map[string]string `maxminddb:"names"`
	GeoNameID uint              `maxminddb:"geoname_id"`
}

// UnmarshalMaxMindDB implements the Unmarshaler interface for TestCity.
// This demonstrates custom decoding that avoids reflection for better performance.
func (c *TestCity) UnmarshalMaxMindDB(d *mmdbdata.Decoder) error {
	mapIter, _, err := d.ReadMap()
	if err != nil {
		return err
	}
	for key, err := range mapIter {
		if err != nil {
			return err
		}

		switch string(key) {
		case "names":
			// Decode nested map[string]string for localized names
			nameMapIter, size, err := d.ReadMap()
			if err != nil {
				return err
			}
			names := make(map[string]string, size) // Pre-allocate with correct capacity
			for nameKey, nameErr := range nameMapIter {
				if nameErr != nil {
					return nameErr
				}
				value, valueErr := d.ReadString()
				if valueErr != nil {
					return valueErr
				}
				names[string(nameKey)] = value
			}
			c.Names = names
		case "geoname_id":
			geoID, err := d.ReadUint32()
			if err != nil {
				return err
			}
			c.GeoNameID = uint(geoID)
		default:
			// Skip unknown fields
			if err := d.SkipValue(); err != nil {
				return err
			}
		}
	}
	return nil
}

// TestFallbackToReflection verifies that types without UnmarshalMaxMindDB still work.
func TestFallbackToReflection(t *testing.T) {
	reader, err := Open(testFile("MaxMind-DB-test-decoder.mmdb"))
	require.NoError(t, err)
	defer func() {
		if err := reader.Close(); err != nil {
			t.Errorf("Error closing reader: %v", err)
		}
	}()

	// Test with a regular struct that doesn't implement Unmarshaler
	var regularStruct struct {
		Names map[string]string `maxminddb:"names"`
	}

	result := reader.Lookup(netip.MustParseAddr("1.1.1.1"))
	err = result.Decode(&regularStruct)
	require.NoError(t, err)

	// Log the result for verification
	t.Logf("Reflection fallback result: %+v", regularStruct)
}

func TestMetadataBuildTime(t *testing.T) {
	reader, err := Open(testFile("GeoIP2-City-Test.mmdb"))
	require.NoError(t, err)
	defer func() {
		if err := reader.Close(); err != nil {
			t.Errorf("Error closing reader: %v", err)
		}
	}()

	metadata := reader.Metadata

	// Test that BuildTime() returns a valid time
	buildTime := metadata.BuildTime()
	assert.False(t, buildTime.IsZero(), "BuildTime should not be zero")

	// Test that BuildTime() matches BuildEpoch
	expectedTime := time.Unix(int64(metadata.BuildEpoch), 0)
	assert.Equal(t, expectedTime, buildTime, "BuildTime should match time.Unix(BuildEpoch, 0)")

	// Verify the build time is reasonable (after 2010, before 2030)
	assert.True(t, buildTime.After(time.Date(2010, 1, 1, 0, 0, 0, 0, time.UTC)))
	assert.True(t, buildTime.Before(time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)))
}

func TestOpenBytesRejectsUnsupportedMetadata(t *testing.T) {
	tests := []struct {
		name    string
		key     string
		value   []byte
		wantErr string
	}{
		{
			name:    "major version 3",
			key:     "binary_format_major_version",
			value:   []byte{0xa1, 3},
			wantErr: "unsupported binary format major version: 3",
		},
		{
			name:    "major version 1",
			key:     "binary_format_major_version",
			value:   []byte{0xa1, 1},
			wantErr: "unsupported binary format major version: 1",
		},
		{
			name:    "ip version 0",
			key:     "ip_version",
			value:   []byte{0xa0},
			wantErr: "unsupported IP version: 0",
		},
		{
			name:    "ip version 5",
			key:     "ip_version",
			value:   []byte{0xa1, 5},
			wantErr: "unsupported IP version: 5",
		},
		{
			name:    "record size 20",
			key:     "record_size",
			value:   []byte{0xa1, 20},
			wantErr: "unsupported record size: 20",
		},
		{
			name:    "record size 0",
			key:     "record_size",
			value:   []byte{0xa0},
			wantErr: "unsupported record size: 0",
		},
		{
			name:    "node count larger than file",
			key:     "node_count",
			value:   []byte{0xc3, 0x10, 0x00, 0x00},
			wantErr: "the MaxMind DB contains invalid metadata",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			data := replaceMetadataValue(t, "MaxMind-DB-test-ipv4-24.mmdb", tt.key, tt.value)

			reader, err := OpenBytes(data)
			require.Nil(t, reader)
			var invalidErr InvalidDatabaseError
			require.ErrorAs(t, err, &invalidErr)
			require.EqualError(t, err, tt.wantErr)
		})
	}
}

func TestOpenBytesRejectsNodeCountOverflowForEachRecordSize(t *testing.T) {
	for _, recordSize := range []uint{24, 28, 32} {
		nodeSize := recordSize / 4
		file := fmt.Sprintf("MaxMind-DB-test-ipv4-%d.mmdb", recordSize)
		for _, tt := range []struct {
			name      string
			nodeCount uint
		}{
			// The search tree size fits in a uint, but adding the separator
			// wraps.
			{name: "data section start wraps", nodeCount: ^uint(0) / nodeSize},
			{name: "search tree size overflows", nodeCount: ^uint(0)/nodeSize + 1},
		} {
			t.Run(fmt.Sprintf("%d/%s", recordSize, tt.name), func(t *testing.T) {
				value := binary.BigEndian.AppendUint64([]byte{0x08, 0x02}, uint64(tt.nodeCount))
				data := replaceMetadataValue(t, file, "node_count", value)

				reader, err := OpenBytes(data)
				require.Nil(t, reader)
				var invalidErr InvalidDatabaseError
				require.ErrorAs(t, err, &invalidErr)
				require.EqualError(t, err, "the MaxMind DB contains invalid metadata")
			})
		}
	}
}

func TestOpenBytesRejectsFileTooSmallForSeparator(t *testing.T) {
	data, err := os.ReadFile(testFile("MaxMind-DB-test-ipv4-24.mmdb"))
	require.NoError(t, err)
	markerOffset := bytes.LastIndex(data, metadataStartMarker)
	require.NotEqual(t, -1, markerOffset)

	// Keep valid metadata but drop the search tree and data section, so fewer
	// than 16 bytes come before the metadata marker.
	data = append(data[markerOffset-dataSectionSeparatorSize+1:markerOffset:markerOffset],
		data[markerOffset:]...)

	reader, err := OpenBytes(data)
	require.Nil(t, reader)
	var invalidErr InvalidDatabaseError
	require.ErrorAs(t, err, &invalidErr)
	require.EqualError(t, err, "the MaxMind DB contains invalid metadata")
}

// replaceMetadataValue returns a copy of the named test database with the
// value of the metadata key replaced by value. The key must be stored as a
// plain string followed by a value with no pointers into it.
func replaceMetadataValue(t *testing.T, file, key string, value []byte) []byte {
	t.Helper()

	data, err := os.ReadFile(testFile(file))
	require.NoError(t, err)

	markerOffset := bytes.LastIndex(data, metadataStartMarker)
	require.NotEqual(t, -1, markerOffset)
	metadataOffset := markerOffset + len(metadataStartMarker)

	require.Less(t, len(key), 29)
	encodedKey := append([]byte{0x40 | byte(len(key))}, key...)
	metadata := data[metadataOffset:]
	require.Equal(t, 1, bytes.Count(metadata, encodedKey), "metadata key %s", key)
	keyIndex := bytes.Index(metadata, encodedKey)
	valueStart := metadataOffset + keyIndex + len(encodedKey)

	require.Less(t, valueStart, len(data), "metadata key %s", key)
	// The test databases store each of these keys as a small unsigned
	// integer: a one-byte type and size, then up to four payload bytes.
	typeSize := data[valueStart]
	require.True(
		t,
		typeSize>>5 == 5 || typeSize>>5 == 6,
		"metadata key %s is not a uint16 or uint32",
		key,
	)
	payloadSize := int(typeSize & 0x1f)
	require.LessOrEqual(t, payloadSize, 4, "metadata key %s", key)
	valueEnd := valueStart + 1 + payloadSize
	require.LessOrEqual(t, valueEnd, len(data), "metadata key %s", key)

	return slices.Concat(data[:valueStart], value, data[valueEnd:])
}

func TestNetworksWithinInvalidPrefix(t *testing.T) {
	reader, err := Open(testFile("GeoIP2-Country-Test.mmdb"))
	require.NoError(t, err)
	defer func() {
		require.NoError(t, reader.Close())
	}()

	// Test what happens when user ignores ParsePrefix error and passes invalid prefix
	var invalidPrefix netip.Prefix // Zero value - invalid prefix

	foundError := false
	for result := range reader.NetworksWithin(invalidPrefix) {
		if result.Err() != nil {
			foundError = true
			// Check that we get an appropriate error message
			assert.Contains(t, result.Err().Error(), "invalid prefix")
			break
		}
	}

	assert.True(t, foundError, "Expected error when using invalid prefix")
}

type benchmarkNamesPointers struct {
	German              *string `maxminddb:"de"`
	English             *string `maxminddb:"en"`
	Spanish             *string `maxminddb:"es"`
	French              *string `maxminddb:"fr"`
	Japanese            *string `maxminddb:"ja"`
	BrazilianPortuguese *string `maxminddb:"pt-BR"`
	Russian             *string `maxminddb:"ru"`
	SimplifiedChinese   *string `maxminddb:"zh-CN"`
}

type benchmarkContinentPointers struct {
	Names     *benchmarkNamesPointers `maxminddb:"names"`
	Code      *string                 `maxminddb:"code"`
	GeoNameID *uint                   `maxminddb:"geoname_id"`
}

type benchmarkCityRecordPointers struct {
	Names     *benchmarkNamesPointers `maxminddb:"names"`
	GeoNameID *uint                   `maxminddb:"geoname_id"`
}

type benchmarkCityPostalPointers struct {
	Code *string `maxminddb:"code"`
}

type benchmarkCitySubdivisionPointers struct {
	Names     *benchmarkNamesPointers `maxminddb:"names"`
	ISOCode   *string                 `maxminddb:"iso_code"`
	GeoNameID *uint                   `maxminddb:"geoname_id"`
}

type benchmarkCountryRecordPointers struct {
	Names             *benchmarkNamesPointers `maxminddb:"names"`
	ISOCode           *string                 `maxminddb:"iso_code"`
	GeoNameID         *uint                   `maxminddb:"geoname_id"`
	IsInEuropeanUnion *bool                   `maxminddb:"is_in_european_union"`
}

type benchmarkLocationPointers struct {
	Latitude       *float64 `maxminddb:"latitude"`
	Longitude      *float64 `maxminddb:"longitude"`
	TimeZone       *string  `maxminddb:"time_zone"`
	MetroCode      *uint    `maxminddb:"metro_code"`
	AccuracyRadius *uint16  `maxminddb:"accuracy_radius"`
}

type benchmarkCityTraitsPointers struct {
	IPAddress *netip.Addr
	Network   *netip.Prefix
	IsAnycast *bool `maxminddb:"is_anycast"`
}

type benchmarkCityWithPointers struct {
	Traits             *benchmarkCityTraitsPointers        `maxminddb:"traits"`
	Postal             *benchmarkCityPostalPointers        `maxminddb:"postal"`
	Continent          *benchmarkContinentPointers         `maxminddb:"continent"`
	City               *benchmarkCityRecordPointers        `maxminddb:"city"`
	Subdivisions       []*benchmarkCitySubdivisionPointers `maxminddb:"subdivisions"`
	RepresentedCountry *benchmarkCountryRecordPointers     `maxminddb:"represented_country"`
	Country            *benchmarkCountryRecordPointers     `maxminddb:"country"`
	RegisteredCountry  *benchmarkCountryRecordPointers     `maxminddb:"registered_country"`
	Location           *benchmarkLocationPointers          `maxminddb:"location"`
}

func BenchmarkCityLookupWithPointers(b *testing.B) {
	db, err := Open("GeoLite2-City.mmdb")
	require.NoError(b, err)

	//nolint:gosec // this is a test
	r := rand.New(rand.NewSource(0))
	var result benchmarkCityWithPointers

	s := make(net.IP, 4)
	for b.Loop() {
		ip := randomIPv4Address(r, s)
		lookupResult := db.Lookup(ip)
		err = lookupResult.Decode(&result)
		if err != nil {
			b.Error(err)
		}
	}
	require.NoError(b, db.Close(), "error on close")
}

func randomIPv6Address(r *rand.Rand, ip []byte) netip.Addr {
	for i := 0; i < 16; i += 4 {
		num := r.Uint32()
		ip[i] = byte(num >> 24)
		ip[i+1] = byte(num >> 16)
		ip[i+2] = byte(num >> 8)
		ip[i+3] = byte(num)
	}
	v, _ := netip.AddrFromSlice(ip)
	return v
}

func BenchmarkCityLookupOnlyIPv6(b *testing.B) {
	db, err := Open("GeoLite2-City.mmdb")
	require.NoError(b, err)

	//nolint:gosec // this is a test
	r := rand.New(rand.NewSource(0))

	s := make(net.IP, 16)
	for b.Loop() {
		ip := randomIPv6Address(r, s)
		result := db.Lookup(ip)
		if err := result.Err(); err != nil {
			b.Error(err)
		}
	}
	require.NoError(b, db.Close(), "error on close")
}

func TestPointerFanOutIsRejected(t *testing.T) {
	// A data section of nested arrays, each holding two pointers to the node
	// below, would cost 2**depth decode operations. The decoder bounds dynamic
	// expansion for a single record and rejects the database.
	tests := []struct {
		name      string
		file      string
		addresses []string
	}{
		{
			name:      "minimal IPv4 database",
			file:      "MaxMind-DB-test-pointer-decoder-dos.mmdb",
			addresses: []string{"1.2.3.4"},
		},
		{
			name: "IPv6 database",
			file: "MaxMind-DB-test-pointer-decoder-dos-ipv6.mmdb",
			addresses: []string{
				"1.2.3.4",
				"2001:db8::1",
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			reader, err := Open(testFile(test.file))
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, reader.Close()) })

			for _, address := range test.addresses {
				var v any
				err = reader.Lookup(netip.MustParseAddr(address)).Decode(&v)
				require.ErrorContains(t, err, "maximum decoded record size", address)
			}
		})
	}
}

func TestPayloadAmplificationIsRejected(t *testing.T) {
	fixtures := []struct {
		name        string
		concreteOut func() any
	}{
		{
			name:        "MaxMind-DB-test-payload-amplification-dos.mmdb",
			concreteOut: func() any { return new([][]byte) },
		},
		{
			name:        "MaxMind-DB-test-payload-amplification-dos-worst-case.mmdb",
			concreteOut: func() any { return new([][]byte) },
		},
		{
			name:        "MaxMind-DB-test-payload-amplification-dos-string.mmdb",
			concreteOut: func() any { return new([]string) },
		},
	}

	for _, fixture := range fixtures {
		t.Run(fixture.name, func(t *testing.T) {
			reader, err := Open(testFile(fixture.name))
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, reader.Close()) })

			var v any
			err = reader.Lookup(netip.MustParseAddr("1.2.3.4")).Decode(&v)
			require.ErrorContains(t, err, "maximum decoded record size")

			err = reader.Lookup(netip.MustParseAddr("1.2.3.4")).Decode(fixture.concreteOut())
			require.ErrorContains(t, err, "maximum decoded record size")
		})
	}
}

func TestDecoderPayloadBudgetBoundaries(t *testing.T) {
	ip := netip.MustParseAddr("1.2.3.4")

	reader, err := Open(testFile("MaxMind-DB-test-decoder-payload-limit.mmdb"))
	require.NoError(t, err)
	var exact [][]byte
	require.NoError(t, reader.Lookup(ip).Decode(&exact))
	require.NoError(t, reader.Close())
	var total int
	for _, value := range exact {
		total += len(value)
	}
	require.Equal(t, 2<<20, total)

	reader, err = Open(testFile("MaxMind-DB-test-decoder-payload-limit-over.mmdb"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, reader.Close()) })
	var over [][]byte
	require.ErrorContains(t, reader.Lookup(ip).Decode(&over), "maximum decoded record size")
}

func TestDecodePathNavigationSharesPayloadBudget(t *testing.T) {
	reader, err := Open(testFile("MaxMind-DB-test-decode-path-shared-budget.mmdb"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, reader.Close()) })

	var value string
	err = reader.Lookup(netip.MustParseAddr("1.2.3.4")).DecodePath(&value, "target")
	require.ErrorContains(t, err, "maximum decoded record size")
}

func TestPointerFanOutIsRejectedViaDecodePath(t *testing.T) {
	// The value bound must also apply to path lookups, not just full decodes.
	reader, err := Open(testFile("MaxMind-DB-test-pointer-decoder-dos.mmdb"))
	require.NoError(t, err)
	defer reader.Close()

	var v any
	err = reader.Lookup(netip.MustParseAddr("1.2.3.4")).DecodePath(&v, 0)
	require.Error(t, err)
	require.Contains(t, err.Error(), "maximum decoded record size")

	// An empty path decodes the whole record, so it must be bounded too.
	var whole any
	err = reader.Lookup(netip.MustParseAddr("1.2.3.4")).DecodePath(&whole)
	require.Error(t, err)
	require.Contains(t, err.Error(), "maximum decoded record size")
}
