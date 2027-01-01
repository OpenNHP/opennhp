//go:build darwin || linux

package pqknock

import (
	"bytes"
	"errors"
	"io"
	"os"

	"golang.org/x/sys/unix"
)

const journalLimit = 4096

type replayID [32]byte

// One local writer, one trusted server directory, no automatic eviction.
type journal struct {
	failed error
	file   *os.File
	header []byte
	seen   map[replayID]bool
}

func journalHeader(server publicKey) []byte {
	return digest([]byte(suite+"replay"), server[:])
}

func openJournal(home *os.Root, server publicKey) (*journal, error) {
	f, err := home.OpenFile("journal", os.O_RDWR|os.O_APPEND|unix.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	j := &journal{file: f, header: journalHeader(server), seen: make(map[replayID]bool)}
	if err = unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err == nil {
		err = j.load()
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	return j, nil
}

func (j *journal) load() error {
	header := j.header
	buf := make([]byte, len(header))
	if _, err := io.ReadFull(j.file, buf); err != nil || !bytes.Equal(header, buf) {
		return errors.New("missing or incorrect server journal header")
	}
	for {
		var id replayID
		_, err := io.ReadFull(j.file, id[:])
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		if _, err = io.ReadFull(j.file, buf); err != nil {
			return err
		}
		if !bytes.Equal(buf, digest(header, id[:])) || j.seen[id] || len(j.seen) >= journalLimit {
			return errors.New("invalid replay journal")
		}
		j.seen[id] = true
	}
}

// Call serially with the result of verifier.verify. Record before reporting acceptance.
func (j *journal) reserve(v verified, now int64) (bool, error) {
	if j.failed != nil {
		return false, j.failed
	}
	var id replayID
	copy(id[:16], v.agent[:])
	copy(id[16:], v.operation[:])
	if now < 0 || v.expiry <= now || v.expiry-now > lifetime || j.seen[id] {
		return false, nil
	}
	if len(j.seen) >= journalLimit {
		return false, errors.New("lab journal full, rotate server keys")
	}
	record := append(id[:], digest(j.header, id[:])...)
	if _, err := j.file.Write(record); err != nil {
		j.failed = err
		return false, err
	}
	if err := j.file.Sync(); err != nil {
		j.failed = err
		return false, err
	}
	j.seen[id] = true
	return true, nil
}
