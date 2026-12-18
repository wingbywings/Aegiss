"""Build a schema-37 recovery binary with the missing backup policies, without touching the checkout."""
import json
from pathlib import Path
import subprocess
import sys
import tempfile

root = Path(__file__).resolve().parents[1]
with tempfile.TemporaryDirectory() as tmp:
    overlay = Path(tmp)/"overlay.json"
    replace = {str(f):"" for f in (root/"db/runstore/migrations").glob("*.sql") if int(f.name[:6])>37}
    overlay.write_text(json.dumps({"Replace":replace}))
    subprocess.run(["go","build","-overlay",str(overlay),"-o",str(Path(sys.argv[1]).resolve()),"./cmd/aegiss-recovery"],cwd=root,check=True)
