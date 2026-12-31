import json
import sys

import numpy as np

a = np.array(json.load(sys.stdin))
print(json.dumps({"mean": a.mean(), "std": a.std(), "median": np.median(a)}))
