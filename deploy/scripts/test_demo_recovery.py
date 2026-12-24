import hashlib
import io
import sqlite3
from contextlib import closing
import tarfile
import unittest
from pathlib import Path
from tempfile import TemporaryDirectory
from unittest.mock import patch

from check_demo_recovery import PAYLOAD, decrypt, verify, restore_database


def sample(role, extra=(), omit=None, tamper=None):
    prefix = f"home/ec2-user/nhp-{role}/"
    paths = [prefix + p for p in PAYLOAD[role]]
    paths += [prefix + "etc/config.toml", f"etc/systemd/system/nhp-{role}d.service"]
    if role == "server":
        paths += [prefix + "etc/xdp.toml", prefix + "data/nhp_server.db",
                  "etc/systemd/system/nhp-serverd.service.d/10-ebpf.conf"]
    else:
        paths += ["etc/systemd/system/nhp-acd.service.d/10-ebpf-backstop.conf",
                  "etc/systemd/system/nhp-ac-backstop-boot.service",
                  "usr/local/sbin/nhp-ac-backstop.sh"]
    data = io.BytesIO()
    with tarfile.open(fileobj=data, mode="w:gz") as archive:
        for p in paths + list(extra):
            if omit and p.endswith(omit):
                continue
            entry = tarfile.TarInfo(p)
            entry.mode = 0o755
            content = b"y" if tamper and p.endswith(tamper) else b"x"
            if p.endswith("nhp_server.db"):
                with closing(sqlite3.connect(":memory:")) as db:
                    db.executescript("CREATE TABLE agent_keys(usr_id, dev_id, public_key);"
                                     "CREATE TABLE otp_records(usr_id, dev_id, otp_code, pub_key);")
                    content = db.serialize()
            entry.size = len(content)
            archive.addfile(entry, io.BytesIO(content))
    data.seek(0)
    return data


class Recovery(unittest.TestCase):
    def setUp(self):
        self.hashes = {r: dict.fromkeys(files, hashlib.sha256(b"x").hexdigest())
                       for r, files in PAYLOAD.items()}

    def test_invalid_database(self):
        with self.assertRaises(sqlite3.Error):
            restore_database(b"broken")
        with closing(sqlite3.connect(":memory:")) as db:
            db.execute("CREATE TABLE agent_keys(id INTEGER PRIMARY KEY)")
            with self.assertRaisesRegex(ValueError, "identity tables"):
                restore_database(db.serialize())
            db.execute("CREATE TABLE otp_records(id INTEGER REFERENCES agent_keys(id))")
            with self.assertRaisesRegex(ValueError, "identity columns"):
                restore_database(db.serialize())
            db.execute("INSERT INTO otp_records VALUES (42)")
            with self.assertRaisesRegex(ValueError, "invalid references"):
                restore_database(db.serialize())

    @patch("check_demo_recovery.subprocess.run")
    def test_require_encryption(self, run):
        ok = b"[GNUPG:] DECRYPTION_OKAY\n"
        for status in (b"[GNUPG:] PLAINTEXT\n", ok * 2, ok + b"[GNUPG:] DECRYPTION_FAILED\n"):
            run.return_value.stderr = status
            with self.assertRaises(ValueError):
                decrypt(b"input")
        run.return_value.stderr = ok
        self.assertEqual(decrypt(b"input"), run.return_value.stdout)

    def test_list_manifest(self):
        with self.assertRaises(ValueError):
            verify("ac", sample("ac"), list(PAYLOAD["ac"]))

    def test_matched(self):
        for r in PAYLOAD:
            verify(r, sample(r), self.hashes[r])

    def test_live_wal_snapshot(self):
        with TemporaryDirectory() as tmp:
            live, snapshot = Path(tmp) / "live.db", Path(tmp) / "snapshot.db"
            with closing(sqlite3.connect(live)) as db, closing(sqlite3.connect(snapshot)) as copy:
                self.assertEqual(db.execute("PRAGMA journal_mode=WAL").fetchone(), ("wal",))
                db.execute("PRAGMA wal_autocheckpoint=0")
                db.executescript("CREATE TABLE agent_keys(usr_id, dev_id, public_key);"
                                 "CREATE TABLE otp_records(usr_id, dev_id, otp_code, pub_key);")
                db.execute("PRAGMA wal_checkpoint(TRUNCATE)")
                with db:
                    db.execute("INSERT INTO agent_keys VALUES (1, 2, 3)")
                self.assertGreater(Path(str(live) + "-wal").stat().st_size, 0)
                with self.assertRaisesRegex(ValueError, "standalone"):
                    restore_database(live.read_bytes())
                db.backup(copy)
                self.assertEqual(copy.execute("PRAGMA journal_mode=DELETE").fetchone(), ("delete",))
                self.assertEqual(db.execute("PRAGMA journal_mode").fetchone(), ("wal",))
            data = snapshot.read_bytes()
            restore_database(data)
            with closing(sqlite3.connect(":memory:")) as result:
                result.deserialize(data)
                self.assertEqual(result.execute("SELECT * FROM agent_keys").fetchall(), [(1, 2, 3)])

    def test_legacy_ac_filter(self):
        legacy = "home/ec2-user/nhp-ac/etc/nhp_ebpf_xdp.o"
        verify("ac", sample("ac", [legacy]), self.hashes["ac"])
        with self.assertRaises(ValueError):
            verify("ac", sample("ac", [legacy], tamper=legacy), self.hashes["ac"])

    def test_wrong_payload(self):
        for r, paths in PAYLOAD.items():
            for path in paths:
                with self.subTest(role=r, path=path), self.assertRaises(ValueError):
                    verify(r, sample(r, tamper=path), self.hashes[r])

    def test_partial_manifest(self):
        del self.hashes["ac"]["etc/tc_egress.o"]
        with self.assertRaises(ValueError):
            verify("ac", sample("ac"), self.hashes["ac"])

    def test_missing_state(self):
        for r, suffix in [("ac", "backstop.sh"), ("server", "nhp_server.db"),
                          ("server", "10-ebpf.conf"), ("ac", "nhp-acd.service")]:
            with self.subTest(path=suffix), self.assertRaises(ValueError):
                verify(r, sample(r, omit=suffix), self.hashes[r])

    def test_unsafe_state(self):
        for name in ["../etc", "/etc", "p/./x", "db.db-wal", "db.db-shm",
                     "home/ec2-user/nhp-ac/etc/config.toml",
                     "home/ec2-user/nhp-server/etc/config.toml"]:
            with self.subTest(name=name), self.assertRaises(ValueError):
                verify("server", sample("server", [name]), self.hashes["server"])


if __name__ == "__main__":
    unittest.main()
