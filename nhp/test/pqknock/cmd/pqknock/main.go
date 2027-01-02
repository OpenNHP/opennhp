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
	case len(args) == 7 && args[0] == "gateway":
		err = pqknock.Gateway(args[1], args[2], args[3], args[4], args[5], args[6])
	case len(args) == 5 && args[0] == "request":
		var operation string
		operation, err = pqknock.Request(args[1], args[2], args[3], args[4])
		if err == nil {
			fmt.Println(operation)
		}
	case len(args) == 5 && args[0] == "controller":
		err = pqknock.ServeController(args[1], args[2], args[3], args[4])
	case len(args) == 7 && args[0] == "resource":
		err = pqknock.ServeResource(args[1], args[2], args[3], args[4], args[5], args[6])
	case len(args) >= 8 && (len(args)-5)%3 == 0 && args[0] == "resources":
		var routes []pqknock.Route
		for i := 5; i < len(args); i += 3 {
			routes = append(routes, pqknock.Route{Name: args[i], Socket: args[i+1], Path: args[i+2]})
		}
		err = pqknock.ServeResources(args[1], args[2], args[3], args[4], routes...)
	case len(args) == 8 && args[0] == "port":
		err = pqknock.ServePort(args[1], args[2], args[3], args[4], args[5], args[6], args[7])
	case len(args) == 8 && args[0] == "forward":
		err = pqknock.ForwardPort(args[1], args[2], args[3], args[4], args[5], args[6], args[7])
	case len(args) == 6 && args[0] == "fetch":
		var body []byte
		body, err = pqknock.Fetch(args[1], args[2], args[3], args[4], args[5])
		if err == nil {
			_, err = os.Stdout.Write(body)
			clear(body)
		}
	case len(args) == 6 && args[0] == "use":
		err = pqknock.Use(args[1], args[2], args[3], args[4], args[5])
		if err == nil {
			fmt.Println("controller confirmed one use")
		}
	default:
		fmt.Fprintln(os.Stderr, `usage: pqknock keygen agent|server|ac|issuer|replica-server|replica-ac NEW_DIR
       pqknock knock|knock-ack|request AGENT_DIR SERVER_PUBLIC IP:PORT RESOURCE
       pqknock serve SERVER_DIR AGENT_PUBLIC IP:PORT RESOURCE
       pqknock serve-policy|serve-ack SERVER_DIR POLICY IP:PORT
       pqknock gateway SERVER_DIR POLICY IP:PORT ISSUER_DIR AC_PUBLIC AC_IP:PORT
       pqknock controller AC_DIR ISSUER_PUBLIC POLICY IP:PORT
       pqknock resource AC_DIR ISSUER_PUBLIC POLICY IP:PORT RESOURCE ABSOLUTE_SOCKET
       pqknock resources AC_DIR ISSUER_PUBLIC POLICY IP:PORT RESOURCE ABSOLUTE_SOCKET GET_PATH [RESOURCE ABSOLUTE_SOCKET GET_PATH ...]
       pqknock port AC_DIR ISSUER_PUBLIC POLICY IP:PORT RESOURCE tcp|udp LOOPBACK_TARGET
       pqknock forward AGENT_DIR AC_PUBLIC IP:PORT RESOURCE OPERATION tcp|udp LOOPBACK_BIND
       pqknock use|fetch AGENT_DIR AC_PUBLIC IP:PORT RESOURCE OPERATION`)
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
