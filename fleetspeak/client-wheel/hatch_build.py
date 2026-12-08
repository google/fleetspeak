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

"""Hatchling build hook for Fleetspeak binary payload wheels."""

import os
import pathlib
from typing import Any

from hatchling.builders.hooks.plugin import interface


class CustomBuildHook(interface.BuildHookInterface):
  """Attaches prebuilt binaries and platform tags to the wheel."""

  def initialize(self, version: str, build_data: dict[str, Any]) -> None:
    del version

    package_root = pathlib.Path(os.environ["FLEETSPEAK_PACKAGE_ROOT"])
    if not package_root.is_absolute():
      package_root = (pathlib.Path(self.root) / package_root).resolve()

    payload_files = sorted(p for p in package_root.rglob("*") if p.is_file())
    if not payload_files:
      raise RuntimeError(f"FLEETSPEAK_PACKAGE_ROOT is empty: {package_root}")

    platform_name = os.environ.get("FLEETSPEAK_PLATFORM_NAME")
    if not platform_name:
      platform_name = self.build_config.builder.get_best_matching_tag().split(
          "-", 2
      )[2]

    build_data["pure_python"] = False
    build_data["tag"] = f"py3-none-{platform_name}"

    for path in payload_files:
      rel = path.relative_to(package_root).as_posix()
      build_data["shared_data"][str(path)] = f"{self.metadata.name}/{rel}"
