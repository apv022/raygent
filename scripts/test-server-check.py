"""Synthetic only. Never launch ssh."""
import runpy
from pathlib import Path
from unittest.mock import patch
import os

probe = runpy.run_path(str(Path(__file__).with_name("server-check.py")))
command, summary = probe["command"], probe["summary"]
args = ["audit@fixture.invalid", "backup.service", "verify.service", "/tmp/fixture.pub"]
for i, bad in enumerate(["-oProxyCommand=bad", "x;touch.service", "$(id).service", "secret"]):
    changed = args.copy()
    changed[i] = bad
    try:
        command(*changed)
    except ValueError:
        continue
    raise AssertionError(i)
argv = command(*args)
assert "-oStrictHostKeyChecking=yes" in argv and "-oClearAllForwardings=yes" in argv
assert argv[-2] == args[0] and argv[-1].count(" show ") == 2
unit = "LoadState=loaded\nExecMainExitTimestamp=@800\nResult=success\nExecMainStatus=0"
data = f"degraded\n90%\n{unit}\nEND\n{unit}\n"
with patch.dict(os.environ, SSH_AUTH_SOCK="fixture"), patch("subprocess.Popen") as mock:
    proc = mock.return_value.__enter__.return_value
    proc.stdout.read.return_value = data.encode()
    proc.wait.return_value = 0
    got = summary(probe["read_probe"](argv), 900)
    assert got["backup_unit"] == {"successful_exit_seconds_ago": 100}
    assert got["restore"] == "unknown" and got["snapshot_integrity"] == "unverified"
    for output, code in [(b"x"*4097, 0), (data.encode(), 255)]:
        proc.stdout.read.return_value, proc.wait.return_value = output, code
        try:
            probe["read_probe"](argv)
        except ValueError:
            continue
        raise AssertionError("unsafe probe accepted")
assert summary(data.replace("success", "secret"), 900)["backup_unit"] == "unsuccessful"
assert summary(data, 799)["verification_unit"] == "unknown"
assert summary(data.replace("@800", "Thu 1970-01-01 00:13:20 UTC"), 900) == got
print("PASS synthetic SSH boundaries and unit evidence")
