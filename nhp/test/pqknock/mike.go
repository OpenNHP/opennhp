//go:build pqmike && cgo && (darwin || linux)

package pqknock

/*
#cgo LDFLAGS: -lpqknock
#define __APPLE_USE_RFC_3542 1
#include <netinet/in.h>
#include <stdint.h>
#ifdef __linux__
#define NHP_DF_OPTION IP_MTU_DISCOVER
#define NHP_DF_VALUE IP_PMTUDISC_DO
#else
#define NHP_DF_OPTION IP_DONTFRAG
#define NHP_DF_VALUE 1
#endif
int lab_generate(uint8_t*, uint8_t*);
int lab_exchange(uint8_t*, const uint8_t*, const uint8_t*);
*/
import "C"

const (
	ipv4Option = C.NHP_DF_OPTION
	ipv4Value  = C.NHP_DF_VALUE
)

type mikePair struct {
	public  [144]byte
	private [71]byte
}

func (p *mikePair) generate() bool {
	return C.lab_generate((*C.uint8_t)(&p.public[0]), (*C.uint8_t)(&p.private[0])) != 0
}

func (p *mikePair) exchange(peer [144]byte) (out [32]byte, ok bool) {
	// Upstream tests use nonzero success. This can be an all-ones mask.
	ok = C.lab_exchange((*C.uint8_t)(&out[0]), (*C.uint8_t)(&peer[0]), (*C.uint8_t)(&p.private[0])) != 0
	return out, ok
}
