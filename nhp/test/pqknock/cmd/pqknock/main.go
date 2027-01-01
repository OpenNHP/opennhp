//go:build pqmike && cgo && (darwin || linux)

package main

import (
	"fmt"
	"os"

	"github.com/OpenNHP/opennhp/nhp/test/pqknock"
)

func main() {
	var err error
	args := os.Args[1:]
	switch {
	case len(args) == 3 && args[0] == "keygen":
		err = pqknock.Keygen(args[1], args[2])
	case len(args) == 5 && args[0] == "knock":
		err = pqknock.Knock(args[1], args[2], args[3], args[4])
		if err == nil {
			fmt.Println("sent one knock, delivery unconfirmed")
		}
	case len(args) == 5 && args[0] == "serve":
		err = pqknock.Serve(args[1], args[2], args[3], args[4])
	case len(args) == 4 && args[0] == "serve-policy":
		err = pqknock.ServePolicy(args[1], args[2], args[3])
	case len(args) == 4 && args[0] == "serve-ack":
		err = pqknock.ServeAck(args[1], args[2], args[3])
	case len(args) == 5 && args[0] == "knock-ack":
		err = pqknock.KnockAck(args[1], args[2], args[3], args[4])
		if err == nil {
			fmt.Println("server confirmed admission")
		}
	default:
		fmt.Fprintln(os.Stderr, "usage: pqknock keygen agent|server NEW_DIR\n       pqknock knock|knock-ack AGENT_DIR SERVER_PUBLIC IP:PORT RESOURCE\n       pqknock serve SERVER_DIR AGENT_PUBLIC IP:PORT RESOURCE\n       pqknock serve-policy|serve-ack SERVER_DIR POLICY IP:PORT")
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
