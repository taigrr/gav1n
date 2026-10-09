#!/usr/bin/env python3
"""BD-rate comparison of gav1n vs aomenc (intra or full) on a y4m clip."""
import math, os, re, subprocess, sys

import numpy as np

clip = sys.argv[1]
frames = int(sys.argv[2])
speed_g = sys.argv[3]
speed_a = sys.argv[4]
mode = sys.argv[5] if len(sys.argv) > 5 else "intra"
qs = [20, 28, 36, 44]  # aomenc cq-level; qindex ~= 4x (table)
q2qi = [0, 4, 8, 12, 16, 20, 24, 28, 32, 36, 40, 44, 48, 52, 56, 60, 64, 68, 72, 76, 80, 84, 88, 92, 96, 100,
        104, 108, 112, 116, 120, 124, 128, 132, 136, 140, 144, 148, 152, 156, 160, 164, 168, 172, 176, 180, 184,
        188, 192, 196, 200, 204, 208, 212, 216, 220, 224, 228, 232, 236, 240, 244, 249, 255]
extra = os.environ.get("AOM_EXTRA", "").split()


def ours(q):
    env = dict(os.environ, GAV1N_Y4M=clip, GAV1N_FRAMES=str(frames), GAV1N_Q=str(q2qi[q]), GAV1N_SPEED=speed_g)
    if mode == "intra":
        env["GAV1N_KEYINT"] = "1"
    if mode == "gop":
        env["GAV1N_GOP"] = "16"
    tb = os.environ.get("GAV1N_TESTBIN")
    cmd = [tb, "-test.run", "TestClip", "-test.v"] if tb else ["go", "test", "./internal/encoder/", "-run", "TestClip", "-count=1", "-v"]
    out = subprocess.run(cmd, env=env, capture_output=True, text=True).stdout
    m = re.search(r"bytes=(\d+) .*psnr=([\d.]+) fps=([\d.]+)", out)
    if not m:
        print(out)
        sys.exit(1)
    return int(m.group(1)), float(m.group(2)), float(m.group(3))


def aom(q):
    args = ["aomenc", f"--limit={frames}", "--end-usage=q", f"--cq-level={q}", f"--cpu-used={speed_a}",
            "--psnr", "-o", "/tmp/bdr_a.ivf", "--deltaq-mode=0", "--aq-mode=0"]
    if mode == "intra":
        args += ["--kf-max-dist=0"]
    args += extra + [clip]
    r = subprocess.run(args, capture_output=True, text=True)
    s = (r.stderr + r.stdout).replace("\r", "\n")
    m = re.findall(r"PSNR \(Overall/Avg/Y/U/V\) ([\d.]+).*?(\d+) ms", s)
    size = os.path.getsize("/tmp/bdr_a.ivf") - 32 - 12 * frames
    return size, float(m[-1][0]), frames / (int(m[-1][1]) / 1000)


def bdrate(r1, p1, r2, p2):
    l1, l2 = np.log(r1), np.log(r2)
    c1, c2 = np.polyfit(p1, l1, 3), np.polyfit(p2, l2, 3)
    lo, hi = max(min(p1), min(p2)), min(max(p1), max(p2))
    i1 = np.polyval(np.polyint(c1), hi) - np.polyval(np.polyint(c1), lo)
    i2 = np.polyval(np.polyint(c2), hi) - np.polyval(np.polyint(c2), lo)
    return (math.exp((i2 - i1) / (hi - lo)) - 1) * 100


A, G = [], []
for q in qs:
    a = aom(q)
    g = ours(q)
    A.append(a)
    G.append(g)
    print(f"cq{q}: aom {a[0]}B {a[1]:.3f}dB {a[2]:.2f}fps | gav1n {g[0]}B {g[1]:.3f}dB {g[2]:.2f}fps", flush=True)
print("BD-rate gav1n vs aomenc: %+.2f%%" % bdrate([x[0] for x in A], [x[1] for x in A], [x[0] for x in G], [x[1] for x in G]))
