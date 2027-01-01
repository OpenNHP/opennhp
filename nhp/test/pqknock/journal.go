//go:build darwin || linux

package pqknock

import (
	"bytes"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"io"
	"os"

	"golang.org/x/sys/unix"
)

type journal struct {
	window
	failed  error
	file    *os.File
	home    *os.Root
	header  []byte
	records int
}

func journalHeader(server publicKey) []byte {
	return digest([]byte(suite+"replay/v2"), server[:])
}

func openJournal(home *os.Root, server publicKey) (*journal, error) {
	root, err := home.OpenRoot(".")
	if err != nil {
		return nil, err
	}
	j := &journal{window: newWindow(), home: root, header: journalHeader(server)}
	j.file, err = root.OpenFile("journal", os.O_RDWR|os.O_APPEND|unix.O_NOFOLLOW, 0)
	if err != nil {
		root.Close()
		return nil, err
	}
	if err = j.load(); err != nil {
		j.close()
		return nil, err
	}
	return j, nil
}

func (j *journal) close() {
	j.file.Close()
	j.home.Close()
}

func (j *journal) load() error {
	if err := unix.Flock(int(j.file.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return err
	}
	// An opener may have obtained a descriptor immediately before rotation.
	info, err := j.file.Stat()
	if err != nil {
		return err
	}
	path, err := j.home.Stat("journal")
	if err != nil || !info.Mode().IsRegular() || !os.SameFile(info, path) {
		return errors.New("replay file changed")
	}
	header := make([]byte, len(j.header))
	if _, err = io.ReadFull(j.file, header); err != nil || !bytes.Equal(header, j.header) {
		return errors.New("incorrect server key or unsupported replay journal")
	}
	var record [96]byte // ID, acceptance time, expiry, SHA-384
	for {
		_, err = io.ReadFull(j.file, record[:])
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		if j.records >= compactAt || !bytes.Equal(record[48:], digest(header, record[:48])) {
			return errors.New("invalid replay record")
		}
		now := int64(binary.BigEndian.Uint64(record[32:40]))
		expiry := int64(binary.BigEndian.Uint64(record[40:48]))
		if !j.insert(replayID(record[:32]), now, expiry) {
			return errors.New("invalid replay window")
		}
		j.records++
	}
}

func (j *journal) write(f *os.File, id replayID, expiry int64) error {
	var record [96]byte
	copy(record[:], id[:])
	binary.BigEndian.PutUint64(record[32:40], uint64(j.last))
	binary.BigEndian.PutUint64(record[40:48], uint64(expiry))
	copy(record[48:], digest(j.header, record[:48]))
	_, err := f.Write(record[:])
	return err
}

func replayKey(owner locator, op [16]byte) (id replayID) {
	copy(id[:16], owner[:])
	copy(id[16:], op[:])
	return id
}

// Call serially with a verified request. An I/O failure disables admission.
func (j *journal) reserve(v verified, now int64) (bool, error) {
	if j.failed != nil {
		return false, j.failed
	}
	id := replayKey(v.agent, v.operation)
	if !j.insert(id, now, v.expiry) {
		return false, nil
	}
	if j.records >= compactAt {
		j.failed = j.compact()
	} else {
		j.failed = j.write(j.file, id, v.expiry)
		if j.failed == nil {
			j.failed = j.file.Sync()
		}
		j.records++
	}
	return j.failed == nil, j.failed
}

// Include the triggering operation in the new snapshot, so even an empty
// previous window has a durable timestamp. Hold both locks during rename.
func (j *journal) compact() error {
	dir, err := j.home.Open(".")
	if err != nil {
		return err
	}
	defer dir.Close()
	tmp := "journal.next." + rand.Text()
	next, err := j.home.OpenFile(tmp, os.O_RDWR|os.O_CREATE|os.O_EXCL|os.O_APPEND, 0600)
	if err != nil {
		return err
	}
	defer func() {
		if j.file != next {
			next.Close()
			_ = j.home.Remove(tmp)
		}
	}()
	if err = unix.Flock(int(next.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return err
	}
	if _, err = next.Write(j.header); err != nil {
		return err
	}
	for id, expiry := range j.seen {
		if err = j.write(next, id, expiry); err != nil {
			return err
		}
	}
	if err = next.Sync(); err != nil {
		return err
	}
	if err = j.home.Rename(tmp, "journal"); err != nil {
		return err
	}
	old := j.file
	j.file = next
	j.records = len(j.seen)
	old.Close()
	return dir.Sync()
}
