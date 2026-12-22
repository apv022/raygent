"""Owner-only Linux health probe. No Raygent tool or scheduled entry point."""
import argparse
import calendar
import json
import os
import re
import subprocess
import threading
import time


def command(target, backup, verify, public):
    if not re.fullmatch(r"[a-z_][a-z0-9_-]{0,31}@[A-Za-z0-9][A-Za-z0-9.-]{0,252}", target):
        raise ValueError
    if not re.fullmatch(r"/[A-Za-z0-9_./-]+\.pub", public):
        raise ValueError
    if backup == verify or not all(re.fullmatch(r"[A-Za-z0-9][A-Za-z0-9_.-]{0,90}\.service", u)
                                   for u in (backup, verify)):
        raise ValueError
    # OpenSSH uses the remote account's shell. Only validated literal unit
    # names enter this fixed command. Never include owner or model scripts.
    show = ("/usr/bin/systemctl --no-pager --timestamp=unix show "
            "-p LoadState -p Result -p ExecMainStatus -p ExecMainExitTimestamp ")
    probe = ("export LC_ALL=C TZ=UTC; /usr/bin/systemctl is-system-running; "
             "/usr/bin/df -P / | /usr/bin/awk 'NR==2 {print $5}'; "
             f"{show}{backup} && echo END && {show}{verify}")
    return ["/usr/bin/ssh", "-F", "/dev/null", "-nTa", "-x", "-S", "none",
            "-oBatchMode=yes", "-oStrictHostKeyChecking=yes", "-oUpdateHostKeys=no",
            "-oClearAllForwardings=yes", "-oPreferredAuthentications=publickey",
            "-oIdentitiesOnly=yes", "-oConnectTimeout=6", "-i", public, target, probe]


def read_probe(argv):
    if not os.environ.get("SSH_AUTH_SOCK"):
        raise ValueError
    with subprocess.Popen(argv, stdout=subprocess.PIPE, stderr=subprocess.DEVNULL,
                          env={"SSH_AUTH_SOCK": os.environ["SSH_AUTH_SOCK"], "LC_ALL": "C"}) as proc:
        timer = threading.Timer(15, proc.kill)
        timer.start()
        try:
            data = proc.stdout.read(4097)
            if len(data) > 4096:
                proc.kill()
                raise ValueError
            if proc.wait() != 0:
                raise ValueError
            return data.decode("ascii")
        finally:
            timer.cancel()


def summary(data, now):
    state, disk, units = data.split("\n", 2)
    if state not in ("running", "degraded") or not re.fullmatch(r"(?:100|[0-9]{1,2})%", disk):
        raise ValueError

    def unit(block):
        lines = block.splitlines()
        fields = dict(line.split("=", 1) for line in lines)
        if len(lines) != 4 or len(fields) != 4 or fields.get("LoadState") != "loaded":
            return "unknown"
        stamp = re.fullmatch(r"@([0-9]{1,11})(?:\.[0-9]+)?", fields.get("ExecMainExitTimestamp", ""))
        if stamp:
            exited = int(stamp[1])
        else:
            # Some systemctl versions still format "show" values in UTC.
            try:
                exited = calendar.timegm(time.strptime(fields.get("ExecMainExitTimestamp", ""),
                                                       "%a %Y-%m-%d %H:%M:%S UTC"))
            except (ValueError, OverflowError):
                return "unknown"
        if not 0 < exited <= now:
            return "unknown"
        if fields.get("Result") != "success" or fields.get("ExecMainStatus") != "0":
            return "unsuccessful"
        return {"successful_exit_seconds_ago": now - exited}

    backup, verify = units.split("\nEND\n")
    return {"observed_unix": now, "system": state, "root_used": disk,
            "backup_unit": unit(backup), "verification_unit": unit(verify),
            "snapshot_integrity": "unverified", "restore": "unknown"}


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--approve-read-only", required=True, metavar="USER@HOST")
    parser.add_argument("--backup-unit", required=True)
    parser.add_argument("--verification-unit", required=True)
    parser.add_argument("--public-key", required=True, help="absolute .pub path for the dedicated agent identity")
    args = parser.parse_args()
    try:
        cmd = command(args.approve_read_only, args.backup_unit, args.verification_unit, args.public_key)
        print(json.dumps(summary(read_probe(cmd), int(time.time()))))
    except (ValueError, OSError):
        raise SystemExit("Probe unavailable or invalid. No health or backup conclusion.")
