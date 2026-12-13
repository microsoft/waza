import json
import os
from pathlib import Path

report = Path(os.environ["WAZA_WORKSPACE_DIR"]) / "report.json"
assert json.loads(report.read_text()) == {"status": "ok"}
