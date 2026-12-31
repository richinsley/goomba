# Copied from libmamba data/compile_pyc.py (BSD-3-Clause, see NOTICE). goomba runs
# it as libmamba does: <prefix>/<python> -Wi -u compile_pyc.py, sources on stdin.
# Changed: with GOOMBA_FINAL_PREFIX set, sources below GOOMBA_STAGED_PREFIX are
# recorded in the .pyc files under the final prefix instead.
import os
import sys
from compileall import compile_file
from concurrent.futures import ProcessPoolExecutor


def main():
    max_workers = int(os.environ.get("MAMBA_EXTRACT_THREADS", "0"))
    if max_workers <= 0:
        max_workers = None

    staged = os.environ.get("GOOMBA_STAGED_PREFIX")
    final = os.environ.get("GOOMBA_FINAL_PREFIX")

    results = []
    with sys.stdin:
        with ProcessPoolExecutor(max_workers=max_workers) as executor:
            while True:
                name = sys.stdin.readline().strip()
                if not name:
                    break
                ddir = None
                if staged and final and name.startswith(staged + os.sep):
                    ddir = os.path.dirname(final + name[len(staged):])
                results.append(executor.submit(compile_file, name, ddir=ddir, quiet=1))
            success = all(r.result() for r in results)
    return success


if __name__ == "__main__":
    success = main()
    sys.exit(int(not success))
