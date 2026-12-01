# Copyright 2026 Google Inc.
#
# Licensed under the Apache License, Version 2.0 (the "License");
# you may not use this file except in compliance with the License.
# You may obtain a copy of the License at
#
#     https://www.apache.org/licenses/LICENSE-2.0
#
# Unless required by applicable law or agreed to in writing, software
# distributed under the License is distributed on an "AS IS" BASIS,
# WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
# See the License for the specific language governing permissions and
# limitations under the License.

"""PEP 517 build backend for Fleetspeak binary payload wheels (Python 3.11+)."""

import base64
from collections.abc import Mapping
import csv
import hashlib
import io
import pathlib
import stat
import sysconfig
import tomllib
from typing import Any
import zipfile

_ROOT = pathlib.Path(__file__).resolve().parent


def build_wheel(
    wheel_directory: str,
    config_settings: Mapping[str, Any] | None = None,
    metadata_directory: str | None = None,
) -> str:
  """Builds a platform-tagged wheel from `-C package-root=<dir>`."""
  del metadata_directory
  settings = config_settings or {}
  package_root = settings.get("package-root")
  if not isinstance(package_root, str) or not package_root:
    raise ValueError("Pass -C package-root=<dir> once.")
  root_dir = pathlib.Path(package_root)
  if not root_dir.is_absolute():
    root_dir = (_ROOT / root_dir).resolve()
  payload_files = sorted(p for p in root_dir.rglob("*") if p.is_file())
  if not payload_files:
    raise RuntimeError(f"package-root missing or empty: {root_dir}")

  with (_ROOT / "pyproject.toml").open("rb") as f:
    project = tomllib.load(f)["project"]
  pkg = project["name"]
  dist = pkg.replace("-", "_")
  ver = (_ROOT.parent.parent / "VERSION").read_text(encoding="utf-8").strip()

  plat = settings.get("platform-name") or sysconfig.get_platform()
  if not isinstance(plat, str):
    raise ValueError("Pass -C platform-name=<tag> at most once.")
  if plat.startswith("macosx-"):
    prefix, mac_ver, arch = plat.split("-", 2)
    major = mac_ver.split(".")[0]
    if int(major) > 10:
      plat = f"{prefix}_{major}_0_{arch}"
  tag = plat.lower().replace("-", "_").replace(".", "_").replace(" ", "_")

  wheel_name = f"{dist}-{ver}-py3-none-{tag}.whl"
  data_prefix = f"{dist}-{ver}.data/data/{pkg}"
  dist_info = f"{dist}-{ver}.dist-info"
  maintainers = ", ".join(
      f"{m['name']} <{m['email']}>" for m in project["maintainers"]
  )
  metadata = (
      f"Metadata-Version: 2.1\nName: {pkg}\nVersion: {ver}\n"
      f"Summary: {project['description']}\n"
      f"Home-page: {project['urls']['Homepage']}\n"
      f"Maintainer-email: {maintainers}\nLicense: {project['license']}\n"
      f"Requires-Python: {project['requires-python']}\n"
  ).encode("utf-8")
  wheel_info = (
      "Wheel-Version: 1.0\nGenerator: fleetspeak-build-backend\n"
      f"Root-Is-Purelib: false\nTag: py3-none-{tag}\n"
  ).encode("utf-8")

  records: list[tuple[str, str, str]] = []
  with zipfile.ZipFile(
      pathlib.Path(wheel_directory) / wheel_name, "w", zipfile.ZIP_DEFLATED
  ) as zf:

    def write(target: str | zipfile.ZipInfo, data: bytes) -> None:
      if isinstance(target, str):
        zinfo = zipfile.ZipInfo(target)
        zinfo.external_attr = (stat.S_IFREG | 0o644) << 16
      else:
        zinfo = target
      zinfo.compress_type = zipfile.ZIP_DEFLATED
      zf.writestr(zinfo, data)
      digest = base64.urlsafe_b64encode(hashlib.sha256(data).digest())
      records.append((
          zinfo.filename,
          f"sha256={digest.rstrip(b'=').decode('ascii')}",
          str(len(data)),
      ))

    for path in payload_files:
      arc = f"{data_prefix}/{path.relative_to(root_dir).as_posix()}"
      write(zipfile.ZipInfo.from_file(path, arc), path.read_bytes())
    write(f"{dist_info}/METADATA", metadata)
    write(f"{dist_info}/WHEEL", wheel_info)

    record_arc = f"{dist_info}/RECORD"
    buf = io.StringIO()
    csv.writer(buf, lineterminator="\n").writerows(
        records + [(record_arc, "", "")]
    )
    rec = zipfile.ZipInfo(record_arc)
    rec.compress_type = zipfile.ZIP_DEFLATED
    rec.external_attr = (stat.S_IFREG | 0o644) << 16
    zf.writestr(rec, buf.getvalue().encode("utf-8"))

  return wheel_name
