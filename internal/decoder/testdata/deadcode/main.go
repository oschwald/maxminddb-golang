// Command deadcode is the client that TestLinkerDropsUnusedMethods builds
// and runs. It takes a database path and an IP address, and prints the "ip"
// field of the record.
package main

import (
	"log"
	"net/netip"
	"os"

	"github.com/oschwald/maxminddb-golang/v2"
)

type record struct {
	IP string `maxminddb:"ip"`
}

// UnusedSentinelMethod has no caller, so the linker can drop it.
func (*record) UnusedSentinelMethod() {}

func main() {
	if len(os.Args) != 3 {
		log.Fatal("usage: deadcode <database> <ip>")
	}
	reader, err := maxminddb.Open(os.Args[1])
	if err != nil {
		log.Fatal(err)
	}
	ip, err := netip.ParseAddr(os.Args[2])
	if err != nil {
		log.Fatal(err)
	}
	var r record
	if err := reader.Lookup(ip).Decode(&r); err != nil {
		log.Fatal(err)
	}
	if _, err := os.Stdout.WriteString(r.IP); err != nil {
		log.Fatal(err)
	}
}
