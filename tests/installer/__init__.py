# These tests import `scripts.*`: put the repository root on sys.path, as tests/progress/test_added_lines.py did
# for them while every test sat in one folder and it was imported first.
import sys
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parents[2]))
