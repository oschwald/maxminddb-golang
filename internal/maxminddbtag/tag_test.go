package maxminddbtag

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestLookup(t *testing.T) {
	tests := []struct {
		name    string
		raw     string
		want    string
		wantOK  bool
		wantErr string
	}{
		{name: "empty"},
		{name: "other key", raw: `json:"name"`},
		{name: "value", raw: `maxminddb:"name"`, want: "name", wantOK: true},
		{name: "empty value", raw: `maxminddb:""`, wantOK: true},
		{name: "after other key", raw: `json:"a"  maxminddb:"name"`, want: "name", wantOK: true},
		{name: "first value wins", raw: `maxminddb:"a" maxminddb:"b"`, want: "a", wantOK: true},
		{name: "escaped quote", raw: `maxminddb:"a\"b"`, want: `a"b`, wantOK: true},
		{name: "key text in other value", raw: `json:"maxminddb:\"a\""`},
		{name: "key text in other key", raw: "xmaxminddb:\"\xff\""},
		{
			name:   "invalid UTF-8 in other value",
			raw:    "json:\"\xff\" maxminddb:\"a\"",
			want:   "a",
			wantOK: true,
		},
		{
			name:   "after bad escape in other value",
			raw:    `json:"\q" maxminddb:"a"`,
			want:   "a",
			wantOK: true,
		},
		{name: "after malformed other key", raw: `maxminddbx"a" maxminddb:"b"`},
		{name: "key text in malformed other value", raw: `doc:see maxminddb`},
		{name: "unterminated other value", raw: `json:"a`},
		{name: "missing colon", raw: `maxminddb"name"`, wantErr: "missing quoted value"},
		{name: "missing value", raw: `maxminddb`, wantErr: "missing quoted value"},
		{name: "unterminated", raw: `maxminddb:"name`, wantErr: "unterminated value"},
		{
			name:    "unterminated after escape",
			raw:     `maxminddb:"name\"`,
			wantErr: "unterminated value",
		},
		{name: "invalid UTF-8", raw: "maxminddb:\"\xff\"", wantErr: "must be valid UTF-8"},
		{
			name:    "invalid UTF-8 from escape",
			raw:     `maxminddb:"\xff"`,
			wantErr: "must be valid UTF-8",
		},
		{
			name:    "invalid escape",
			raw:     `maxminddb:"\q"`,
			wantErr: "invalid quoted value: invalid syntax",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok, err := Lookup(tt.raw)
			if tt.wantErr != "" {
				require.EqualError(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tt.want, got)
			require.Equal(t, tt.wantOK, ok)
		})
	}
}

func TestParse(t *testing.T) {
	tests := []struct {
		name    string
		tag     string
		want    Options
		wantErr string
	}{
		{name: "empty", tag: "", want: Options{}},
		{name: "name", tag: "items", want: Options{Name: "items", HasName: true}},
		{name: "ignored", tag: "-", want: Options{Ignored: true}},
		{
			name: "maximum",
			tag:  "items,maxsize:32",
			want: Options{Name: "items", HasName: true, MaxSize: 32, HasMaxSize: true},
		},
		{
			name: "default name maximum zero",
			tag:  ",maxsize:0",
			want: Options{MaxSize: 0, HasMaxSize: true},
		},
		{
			name: "quoted comma name",
			tag:  "'items,primary',maxsize:4",
			want: Options{Name: "items,primary", HasName: true, MaxSize: 4, HasMaxSize: true},
		},
		{
			name: "quoted empty name",
			tag:  "'',maxsize:1",
			want: Options{Name: "", HasName: true, MaxSize: 1, HasMaxSize: true},
		},
		{
			name: "unknown option",
			tag:  "items,future,maxsize:2",
			want: Options{Name: "items", HasName: true, MaxSize: 2, HasMaxSize: true},
		},
		{
			name: "unknown numeric option value",
			tag:  "items,future:1,maxsize:2",
			want: Options{Name: "items", HasName: true, MaxSize: 2, HasMaxSize: true},
		},
		{
			name: "unknown identifier option value",
			tag:  "items,future:value,maxsize:2",
			want: Options{Name: "items", HasName: true, MaxSize: 2, HasMaxSize: true},
		},
		{
			name: "unknown quoted option value",
			tag:  "items,future:'one,two',maxsize:2",
			want: Options{Name: "items", HasName: true, MaxSize: 2, HasMaxSize: true},
		},
		{name: "unknown missing option value", tag: "items,future:", wantErr: "missing value"},
		{name: "underscore spelling", tag: "items,max_size:2", wantErr: "specify \"maxsize\""},
		{name: "capital spelling", tag: "items,MaxSize:2", wantErr: "specify \"maxsize\""},
		{name: "quoted option", tag: "items,'maxsize':2", wantErr: "unnecessarily quoted"},
		{
			name: "quoted digit option",
			tag:  "items,'123',maxsize:2",
			want: Options{Name: "items", HasName: true, MaxSize: 2, HasMaxSize: true},
		},
		{
			name: "quoted empty option",
			tag:  "items,'',maxsize:2",
			want: Options{Name: "items", HasName: true, MaxSize: 2, HasMaxSize: true},
		},
		{
			name:    "invalid UTF-8 from unknown option value escape",
			tag:     `items,future:'\xff'`,
			wantErr: "must be valid UTF-8",
		},
		{name: "invalid UTF-8", tag: "items\xff", wantErr: "must be valid UTF-8"},
		{name: "invalid UTF-8 from name escape", tag: `'\xff'`, wantErr: "must be valid UTF-8"},
		{
			name:    "invalid UTF-8 from option escape",
			tag:     `items,'\xff'`,
			wantErr: "must be valid UTF-8",
		},
		{name: "equals separator", tag: "items,maxsize=2", wantErr: "missing value"},
		{name: "missing value", tag: "items,maxsize:", wantErr: "missing value"},
		{name: "negative value", tag: "items,maxsize:-1", wantErr: "invalid value"},
		{name: "duplicate", tag: "items,maxsize:1,maxsize:2", wantErr: "duplicate"},
		{name: "trailing comma", tag: "items,maxsize:1,", wantErr: "trailing"},
		{name: "unquoted dash name", tag: "-,maxsize:1", wantErr: "must be quoted"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Parse(tt.tag)
			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tt.want, got)
		})
	}
}

func TestLookupUnread(t *testing.T) {
	// The unread text starts at the malformed pair.
	tests := []struct {
		raw, value, unread string
		ok                 bool
	}{
		{raw: `json:"a" maxminddb:"b"`, value: "b", ok: true},
		{raw: `json:"a" xml:"b"`},
		{raw: `json:"a" doc:see x:"y"`, unread: `doc:see x:"y"`},
		{raw: `json:"a" doc:"see x:y`, unread: `doc:"see x:y`},
		{raw: `json:"a maxminddb:"name"`, unread: `name"`},
		// A malformed pair after the maxminddb pair hides nothing.
		{raw: `maxminddb:"a" json:broken`, value: "a", ok: true},
	}
	for _, tt := range tests {
		value, ok, unread, err := LookupUnread(tt.raw)
		require.NoError(t, err, tt.raw)
		require.Equal(t, tt.value, value, tt.raw)
		require.Equal(t, tt.ok, ok, tt.raw)
		require.Equal(t, tt.unread, unread, tt.raw)
	}
}
