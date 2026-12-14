# A locked folder as the dashboard makes it

These files were written by the Kindle dashboard (the companion macOS app,
kept in its own repository; 加密… on a folder of the gallery), not by a
test helper: `vault.json` and one
`.rosp` file per picture. The pictures are the two of `fixtures/covers`.

The password is `fixture-password`. It protects nothing; it is here so that
ReaderOS can be tested against the bytes the dashboard really writes
(`TestALockedFolderOfTheDashboard` in `native/internal/library`).

To make it anew: lock a folder with those two pictures in the dashboard and
copy its files here.
