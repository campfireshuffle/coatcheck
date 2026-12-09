"""Judge each case independently with skills-ref and the MCP SEP-2640 name rule.

An exception counts as a reference rejection, as it does for the skills-ref CLI.
The name rule applies to the parsed frontmatter, not its NFKC-normalized form.
"""

import json
import re
import sys
from pathlib import Path

from skills_ref.parser import parse_frontmatter
from skills_ref.validator import validate


def verdict(skill: Path) -> dict[str, bool]:
    try:
        reference = not validate(skill)
        metadata, _ = parse_frontmatter((skill / "SKILL.md").read_text())
        name = metadata.get("name")
        sep2640 = isinstance(name, str) and re.fullmatch(r"(?!.*--)[a-z0-9]([a-z0-9-]{0,62}[a-z0-9])?", name) is not None
        return {"reference": reference, "sep2640": sep2640}
    except Exception:
        return {"reference": False, "sep2640": False}


corpus = Path(sys.argv[1])
print(json.dumps({case.name: verdict(next(d for d in case.iterdir() if d.is_dir() and not d.is_symlink())) for case in corpus.iterdir()}))
