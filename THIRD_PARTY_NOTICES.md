# Third-party notices

ReaderOS contains, links or is distributed with the components below. Each
keeps its own licence. The release packages carry the licence texts in
`assets/licenses/` (application) and `licenses/` (runtime bundle);
`scripts/device/build-packages.sh` copies them there.

## On the device

| Component | Version | Used for | Licence | Source |
| --- | --- | --- | --- | --- |
| MuPDF | 1.28.7 | PDF and image rendering, statically linked into the `readeros-pdf` helper | **GNU AGPL v3** | `third_party/src/mupdf-1.28.7-source/` (unmodified upstream release, not in git) |
| Dropbear | 2026.94 | SSH server (`dropbearmulti`) | MIT-style | `third_party/src/dropbear-2026.94/` (unmodified, not in git) |
| Droid Sans Fallback | from MuPDF 1.28.7 | Interface font embedded in `readeros` (`native/internal/gfx/font/`) | Apache 2.0 | `native/internal/gfx/font/NOTICE` |
| rime-pinyin-simp, as converted by KOReader | KOReader v2026.07.1 | Pinyin table of the on-screen keyboard (`native/internal/pinyin/table.txt.gz`) | Apache 2.0 | `third_party/src/rime-pinyin-simp-koreader/` (not in git) |
| Go runtime and standard library | see `out/manifest.json` | `readeros` | BSD 3-clause | Go distribution |
| golang.org/x/image, x/sys, x/text | 0.48.0, 0.50.0, 0.44.0 | `readeros` | BSD 3-clause | `native/vendor/golang.org/x/*/LICENSE` |

### What the AGPL asks

MuPDF is licensed under the GNU Affero General Public License v3. Whoever
gives a ReaderOS package to someone else has to offer them the corresponding
source code. That covers the unmodified MuPDF and Dropbear sources, the
ReaderOS sources and the build scripts (`scripts/device/`). ReaderOS itself
is licensed under the AGPL v3 (`LICENSE`). As long as the
packages stay on the owner's own device, nothing has to be published.

## Not on the device

| Component | Version | Used for | Licence | Location |
| --- | --- | --- | --- | --- |
| Zig | 0.17.1 | Cross compiler for the ARM builds | MIT | `.toolchain/zig/` (not in git) |

## Data that is not in the repository

The dictionaries installed on the device are kept in `build/dictionaries/`
with their sources and notices. They are not part of the repository or of
any package. Each one has its own terms; the 國語辭典簡編本 (CC BY-ND 3.0 TW)
must stay unchanged. The sample dictionaries in `fixtures/dictionaries/` are
made for the tests.
