"""Pretends to be a PC with Wake-on-LAN, for the demo stack.

Listens for magic packets on UDP port 9. When one for MAC arrives it
"boots" for BOOT_SECONDS and then accepts TCP connections on port 3389,
like a PC whose Remote Desktop service is up. After AWAKE_SECONDS it goes
back to sleep, so the demo can be repeated.
"""
import os
import socket
import threading
import time

MAC = bytes.fromhex(os.environ.get("MAC", "02:00:00:00:00:01").replace(":", "").replace("-", ""))
BOOT_SECONDS = float(os.environ.get("BOOT_SECONDS", "8"))
AWAKE_SECONDS = float(os.environ.get("AWAKE_SECONDS", "300"))
MAGIC = b"\xff" * 6 + MAC * 16

lock = threading.Lock()
state = "asleep"


def log(msg):
    print(time.strftime("%H:%M:%S"), msg, flush=True)


def set_state(value):
    global state
    with lock:
        state = value


def start_booting():
    """Switches from asleep to booting; returns the state it was in."""
    global state
    with lock:
        previous = state
        if state == "asleep":
            state = "booting"
        return previous


def run_awake():
    time.sleep(BOOT_SECONDS)
    server = socket.create_server(("0.0.0.0", 3389))
    server.settimeout(1)
    set_state("awake")
    log("awake: port 3389 is open")
    deadline = time.monotonic() + AWAKE_SECONDS
    while time.monotonic() < deadline:
        try:
            conn, _ = server.accept()
            conn.close()
        except socket.timeout:
            pass
    server.close()
    set_state("asleep")
    log("asleep again: port 3389 is closed")


def main():
    sock = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
    sock.bind(("0.0.0.0", 9))
    log(f"asleep, waiting for a magic packet for {MAC.hex(':')}")
    while True:
        data, (sender, _) = sock.recvfrom(2048)
        if MAGIC not in data:
            log(f"ignored {len(data)} bytes from {sender}")
            continue
        previous = start_booting()
        if previous != "asleep":
            log(f"magic packet from {sender} ({previous} already)")
            continue
        log(f"magic packet from {sender}: booting for {BOOT_SECONDS:.0f} s")
        threading.Thread(target=run_awake, daemon=True).start()


if __name__ == "__main__":
    main()
