"""Check the daemon and its packet filters in one private recovery archive.

The operator supplies the encrypted archive digest and a separate reviewed
build manifest. Never extract identity data or start a service here.
"""
import argparse
from contextlib import closing
import sqlite3
import hashlib
import io
import json
from pathlib import Path
import resource
import subprocess
import sys
import tarfile


PAYLOAD = {
    "server": {"nhp-serverd", "etc/nhp_server_xdp.o"},
    "ac": {"nhp-acd", "etc/nhp_ac_xdp.o", "etc/tc_egress.o"},
}


def restore_database(data):
    # Exercise the SQLite backup API without putting identity data on disk.
    with closing(sqlite3.connect(":memory:")) as source, closing(sqlite3.connect(":memory:")) as restored:
        source.deserialize(data)
        source.backup(restored)
        restored.execute("PRAGMA trusted_schema=OFF")
        restored.execute("PRAGMA temp_store=MEMORY")
        restored.execute("PRAGMA query_only=ON")
        if restored.execute("PRAGMA integrity_check").fetchall() != [("ok",)]:
            raise ValueError("Database integrity check failed")
        if restored.execute("PRAGMA foreign_key_check").fetchone() is not None:
            raise ValueError("Database has invalid references")
        tables = {row[0] for row in restored.execute("SELECT name FROM sqlite_master WHERE type='table'")}
        if not {"agent_keys", "otp_records"} <= tables:
            raise ValueError("Missing Server identity tables")


def verify(role, stream, hashes):
    if set(hashes) != PAYLOAD[role]:
        raise ValueError("Incomplete build reference")
    unit = f"nhp-{role}d"
    root = f"home/ec2-user/nhp-{role}/"
    expected = {root + path: digest for path, digest in hashes.items()}
    required = {root + "etc/config.toml", f"etc/systemd/system/{unit}.service"}
    if role == "server":
        required.update({root + "data/nhp_server.db", root + "etc/xdp.toml",
                         "etc/systemd/system/nhp-serverd.service.d/10-ebpf.conf"})
    else:
        required.update({"etc/systemd/system/nhp-acd.service.d/10-ebpf-backstop.conf",
                         "etc/systemd/system/nhp-ac-backstop-boot.service",
                         "usr/local/sbin/nhp-ac-backstop.sh"})
    seen = set()
    with tarfile.open(fileobj=stream, mode="r|gz") as archive:
        for member in archive:
            name = member.name
            if name in seen or any(p in ("", ".", "..") for p in name.split("/")):
                raise ValueError("Ambiguous archive path")
            seen.add(name)
            if name.startswith("home/ec2-user/nhp-") and not (name + "/").startswith(root):
                raise ValueError("Mixed service identities")
            if name.endswith((".db-shm", ".db-wal", ".db-journal")):
                raise ValueError("Require a consistent database snapshot")
            if name in expected or name in required:
                if not member.isfile() or not 0 < member.size <= 200_000_000:
                    raise ValueError("Invalid service file")
                if name == root + unit and not member.mode & 0o111:
                    raise ValueError("Daemon is not executable")
            if role == "server" and name == root + "data/nhp_server.db":
                restore_database(archive.extractfile(member).read())
            if name in expected:
                if hashlib.file_digest(archive.extractfile(member), "sha256").hexdigest() != expected[name]:
                    raise ValueError("Build mismatch")
    if not (required | expected.keys()) <= seen:
        raise ValueError("Missing service recovery file")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("role", choices=PAYLOAD)
    parser.add_argument("archive", type=Path)
    parser.add_argument("sha256")
    parser.add_argument("manifest", type=Path)
    args = parser.parse_args()
    resource.setrlimit(resource.RLIMIT_CORE, (0, 0))
    encrypted = args.archive.read_bytes()
    if hashlib.sha256(encrypted).hexdigest() != args.sha256:
        sys.exit("Encrypted archive digest mismatch")
    hashes = json.loads(args.manifest.read_bytes())["hashes"][args.role]
    # Authenticate and finish decryption before processing any member.
    result = subprocess.run(["gpg", "--batch", "--quiet", "--decrypt"],
                            input=encrypted, capture_output=True, check=True)
    verify(args.role, io.BytesIO(result.stdout), hashes)
    print(f"{args.role}: daemon and filter files match the reviewed build")


if __name__ == "__main__":
    try:
        main()
    except (sqlite3.Error, OSError, ValueError, KeyError, TypeError, EOFError, tarfile.TarError,
            subprocess.CalledProcessError):
        sys.exit("Cannot verify the recovery archive. Do not proceed.")
