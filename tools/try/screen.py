# Starts a program in a real terminal, waits, presses Ctrl+C and prints what stands there.
# screen.py <seconds> <program> [arguments]
import os
import re
import sys
import threading
import time

wait, argv = float(sys.argv[1]), sys.argv[2:]
out = []
if os.name == "nt":
    import winpty

    p = winpty.PtyProcess.spawn(argv, dimensions=(40, 160))
    read, write = (lambda: p.read(4096)), p.write
else:
    import pty

    pid, fd = pty.fork()
    if pid == 0:
        os.execvp(argv[0], argv)
    read = lambda: os.read(fd, 4096).decode("utf-8", "replace")
    write = lambda s: os.write(fd, s.encode())


def pump():
    try:
        while True:
            s = read()
            if not s:
                return
            out.append(s)
    except (EOFError, OSError):
        return


t = threading.Thread(target=pump, daemon=True)
t.start()
time.sleep(wait)
for _ in range(3):
    try:
        write("\x03")
    except (EOFError, OSError):
        break
    t.join(4)
    if not t.is_alive():
        break
text = re.sub(r"\x1b\[[0-9;?]*[ -/]*[@-~]|\x1b\][^\x07]*\x07|\x1b[=>()][A-Z0-9]?", " ", "".join(out))
sys.stdout.reconfigure(encoding="utf-8")
print(re.sub(r"[ \t]+", " ", text)[-1800:])
print(f"[{len(text)} characters; ended: {not t.is_alive()}]")
sys.stdout.flush()
os._exit(0)
