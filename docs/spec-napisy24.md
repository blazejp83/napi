# Spec: Napisy24 as a subtitle source

Status: phase 1 implemented 2026-11-28; protocol verified live 2026-11-28
Scope: add [Napisy24.pl](https://napisy24.pl) exact-file search to the per-video pipeline, next to NapiProjekt and OpenSubtitles.

## 1. How napi searches today

The pipeline is `batch.Runner.process` (`internal/batch/batch.go:264`). For each video:

1. **Skip** if subtitles in the first language already exist and `overwrite` is off (`r.existing`).
2. **Hash** once: `napi.FileHash`, the MD5 of the first 10 MiB (`internal/napi/hash.go`). `StepHash`.
3. **Per language in `cfg.Languages`** (`PL`, `ENG`, …):
   1. Stop if a *fallback* language already has a file next to the video.
   2. **NapiProjekt, exact file** (`StepNapi`): `r.download` → `Client.Download` → `POST https://napiprojekt.pl/api/api-napiprojekt3.php` with `mode=17`, `client=NapiProjektPython`, `downloaded_subtitles_id=<md5>`, `downloaded_subtitles_lang=PL|ENG`, `downloaded_subtitles_txt=1`. The XML reply has `<status>success</status>` and base64 `<content>`. A miss → `napi.ErrNotFound`; any other error ends the video as `Failed`. A hit → `r.save` (charset/format detection, SRT conversion, naming, `.bak`) → `Source = FromNapi`.
   3. **OpenSubtitles, exact file** (`StepOS`, only with an API key and not disabled by quota/auth): one search per video by `osdb.FileHash` (the OpenSubtitles moviehash, `internal/osdb/hash.go`), results reused across languages; only `MovieHashMatch` hits count → `Source = FromOS`.
4. **Other release, synced** (`r.similar`, needs `sync` and OpenSubtitles): finds the film (NapiProjekt `mode=2` `MovieInfo`, the IMDb ID from the hash hits, or a title guessed from the file name), ranks candidates (`osdb.Rank`), checks length, syncs with alass → `FromOSSynced`.
5. **Not found:** `res.Movie = r.movie(...)` (NapiProjekt `MovieInfo`), so the card can open the napiprojekt.pl search.

Shared plumbing:
- **Rate limit and retries:** every API call goes through `r.retry`, which waits `RequestGap` (200 ms) since the previous request and retries up to 3 times with backoff while the error is a `*napi.TemporaryError`.
- **Interfaces:** `Downloader`, `MovieLookup` and `OpenSubtitles` are interfaces on `Runner`, and tests inject fakes (`internal/batch/batch_test.go`, `fallback_test.go`). `NewRunner` wires in the real clients.
- **Sync references:** `findReference` (`internal/batch/reference.go:55`) also asks NapiProjekt for an exact match in the *other* language to use as a timing reference.
- **Presentation:**
  - `Source` is turned into text in `app.Describe` (`internal/app/app.go:75`, CLI/report) and `gui/panel.go` (`:266` card summary, `:426` per-file line).
  - `Step` is turned into a label in `gui/panel.go:65`.

## 2. What Napisy24 offers (reverse engineering + live probe)

Source: static analysis of the official Windows client `Napisy24.exe` 1.9.9.0 (`~/samples/napisy24/REPORT.md`, reference code in `~/samples/napisy24/n24_protocol.py`), checked against the live server on 2026-11-28 with `scripts/n24probe.py` (§2.1).

**Bootstrap (optional).** `GET http://subtitles24.com/run/links.php?ver=…` redirects (301) to `http://napisy24.pl/run/links.php`. It answers `OK` followed by `key=value` lines; today `wwwSite=napisy24.pl/run/`. napi can hard-code `http://napisy24.pl/run/` (overridable in config) and skip the bootstrap.

**Search.** `POST http://napisy24.pl/run/CheckSub2.php`, `multipart/form-data`. Plain **http**; no https was tried.

| field | value | required? (probed) |
|---|---|---|
| `postAction` | `CheckSub` | yes |
| `fh` | OpenSubtitles moviehash `%016x` (= `osdb.FileHash`), **encoded** | **yes, this is the match key** |
| `fs` | file size in bytes, encoded | sent |
| `fn` | file name, encoded | sent |
| `md` | MD5 of the first 10 MiB (= `napi.FileHash`), encoded | no: `md` without `fh` → `OK-0` |
| `nl` | `pl`/`en`, encoded | ignored: `en` returns the same Polish file |
| `postVer` | official client sends `v1.99.1` | **no**: missing or `napi 0.8` both work |
| `n24pref`, `n24pref2` | `1` = prefer Napisy24's own translators (official-client options) | not probed |

- **Field encoding is mandatory:** the same request with plain values returns `OK-0|lp:0`. For byte *i* (1-based) of the cp1250 string: `hex2(b XOR ((i*i + 0x7F) & 0xFF))`, each pair **prepended**, uppercase hex. It is obfuscation, not encryption.
- **Small files:** the official client doesn't hash files under 10 MiB; napi does the same.
- **No login needed** for searching. napi can identify itself honestly (own `postVer` and User-Agent) instead of posing as the official client.

**Reply** (always HTTP 200):
```
OK-2[i]|res:1920x960|time:01:54:02|fps:23.976|imdb:1517268|ilea:6|ftitle:Barbie|fyear:2023|fgenres:Adventure|fwstawil:…|ftlumacz:…|fkorekta:|fcover:<url>|fimdb:1517268|napisId:128742|lp:…|tlId:|tlPrc:|tlInfo:||PK\x03\x04…
```
- **Status:** the text before the first `|`.
  - `OK-2`: subtitles attached.
  - `OK-1`: film known (title, year, IMDb, cover), no subtitles.
  - `OK-0`: hash unknown (`OK-0|lp:<n>`).
  - A trailing `i` (`OK-2i`): the server would like media info (the official client's `SubInfo` follow-up). It can be ignored; the subtitles are attached anyway.
- **Header:** `key:value` pairs separated by `|` and **always** ending with `||`, also without a ZIP. Keys observed: `res`, `time`, `fps`, `imdb`, `fimdb`, `ilea`, `ftitle`, `fyear`, `fgenres`, `fwstawil`, `ftlumacz`, `fkorekta`, `fcover`, `napisId`, `lp`, `tlId`, `tlPrc`, `tlInfo`. `imdb` is the number without `tt`; `0` = unknown. Escape: `&#x27;` → `'`.
- **ZIP:** follows `||` only with `OK-2`. It contains the subtitle file (`.srt` in every sample), sometimes plus a `Napisy24.pl.url` shortcut that must be ignored.
- **Subtitle text:** UTF-8 with BOM or cp1250. `subs.Decode` handled all samples. Some files open with a Napisy24 banner cue (".:: Napisy24.pl - Wprost od tłumaczy ::.").
- **Other release:** an `OK-2` file can be made for **another release** of the same film. For Indiana Jones (WEB-DL 1080p XEBEC) the ZIP held `…720p.WEBRip.x264.AAC-YTS.MX.srt`. Its length still matched (last cue 2:34:19, video 2:34:47), so Napisy24 seems to pair releases with the same timing, but this can't be assumed.

**Agent endpoint.** `POST http://napisy24.pl/run/CheckSubAgent.php` with plain fields answers `login error` without agent credentials. It needs a registered agent name and password (`ua`/`ap`). I didn't try credentials belonging to other projects. Not needed, since `CheckSub2.php` works without login.

### 2.1 Probe results (2026-11-28, `scripts/n24probe.py`, 7 films from `Z:\multimedia\Filmy`)

| file | reply | subtitles |
|---|---|---|
| Barbie.2023.1080p.WEB.h264-ETHEL.mkv | `OK-2` | same release, UTF-8, 1875 cues, ends 1:53:51 / video 1:54:02 |
| Drive (2011) (1080p BluRay x265 afm72).mkv | `OK-2` (no metadata, `napisId:0`) | cp1250, 585 cues, ends 1:36:06 / 1:40:16 |
| Leave.The.World.Behind.2023.1080p.WEBRip…YTS.MX.mp4 | `OK-2i` (`imdb:0`) | cp1250, 1437 cues, ends 2:19:24 / 2:21:42 |
| Indiana.Jones…WEB-DL…XEBEC.mkv | `OK-2` | made for a 720p YTS WEBRip, UTF-8, ends 2:34:19 / 2:34:47 |
| Joker (2019) (1080p BluRay x265 10bit Tigole).mkv | `OK-1` | none (film known) |
| Where.the.Crawdads.Sing.2022…RARBG.mp4 | `OK-1` | none (film known, German title returned) |
| Pirates of the Caribbean On Stranger Tides [Esperanza].mkv | `OK-0` | none |

**Timing check (2026-11-29).** NapiProjekt has exact-file Polish subtitles for all four `OK-2` videos. Matching identical lines between the two files gives a median offset of 0.00 s for each film; 80% of lines are within ±0.04 s for Leave the World Behind, which is the 0.1 s resolution of NapiProjekt's MPL2 file. This includes Indiana Jones, whose ZIP entry is named after another release: NapiProjekt serves the same 105,644-byte file for this hash. So a Napisy24 hit that passes the length check was in sync in every sample, and re-syncing hits (phase 2 item A) isn't worth it. The sample is small and biased: these are films NapiProjekt also has.

Field checks on the Barbie file: plain values → `OK-0`; `postVer="napi 0.8"` → `OK-2`; no `postVer` → `OK-2`; `md` only → `OK-0`; `fh` only → `OK-2`; `nl=en` → the same Polish `OK-2`.

### 2.2 Series (probe 2026-11-29)

**Hash lookup on episodes.** The first episode of 18 shows from `Z:\multimedia\Seriale` (`CheckSub2.php`, plus NapiProjekt `mode=17` PL):

| Napisy24 reply | episodes | NapiProjekt also has it |
|---|---|---|
| `OK-2` (subtitles) | 3: Black Bird, Crystal Lake, Foundation S02 | 3 of 3 |
| `OK-1` (episode known) | 4: 11.22.63, Babylon Berlin, His and Hers, Hysteria | 3 of 4 |
| `OK-0` | 11 | 5 of 11 |

- **No new subtitles:** the hash lookup found none that NapiProjekt doesn't already have.
- **IMDb IDs:** for episodes it returns the **episode's** own ID (11.22.63 E01 → 4460418; the series is tt2879552). Some `ftitle` values are the literal `INVALID`.

**The series catalogue is a separate, website-only service:**
1. **Series page:** `https://napisy24.pl/serial/<Title>`, with `+` for spaces (the site's own links), or `/serial?imid=tt<episode id>`. `run/ShowInfo.php?id=tt<id>` redirects there for an episode ID; for the series ID it redirected to a dead third-party site.
   - The page sets `titleN24="<title>"` and `imdbN24="tt<series id>"`.
   - Episodes are rows `<tr id="sezon1x1" data-sezon="1" data-epizod="1" data-nid="92336">`, with title, premiere date and download count.
   - An unknown title still returns HTTP 200, with no episode rows and an empty `imdbN24`.
2. **Versions of an episode:** `POST https://napisy24.pl/run/pages/serial_napis.php` with `serial=<titleN24>&sezon=1&epizod=1&nid=<data-nid>`, anonymous (from `run/js/serial.js`).
   - Returns a JSON array, one entry per version: `{napisid, serial, pobran, table}`.
   - The `table` HTML holds: the release names it was made for, running time, resolution, fps, file size, translator/sync/correction credits, and download links.
3. **Download:** `https://napisy24.pl/download?napisId=<id>&typ=sru|sr|mpl2|mdvd`. **Needs a logged-in Napisy24 account**: anonymous requests get HTTP 403 "Nie masz uprawnień… zaloguj się". The site is Joomla with Community Builder, and accounts are free. The login flow is not reverse-engineered yet, because that needs an account.

**Coverage.** Six of the probed shows have no NapiProjekt subtitles (Heweliusz, a Polish production, aside). The catalogue has 2 of them:
- **11.22.63:** 8 episodes. S01E01 has 3 versions, including BDRip.x264-MAYHEM at **01:20:45**, the exact running time of the local BluRay file.
- **FROM:** 31 episodes. S01E01 has 3 versions (WEBRip ION10 / AMZN TEPES / WEB GOSSIP, 00:52:27–00:52:35).

Apple Cider Vinegar, Boy Swallows Universe, Dying for Sex and East of Eden have no page.

**Conclusion:** for series, Napisy24's value is the catalogue, not the hash lookup. Using it means:
- finding the series page (title guessed from the file name, or the IMDb ID);
- picking the version by release name and running time;
- downloading with the user's Napisy24 login;
- syncing when the version isn't an exact running-time match, through the existing other-release path.

## 3. Behaviour

New order inside the per-language loop:

1. NapiProjekt, exact file (unchanged).
2. **Napisy24, exact file:** new, no account needed, enabled by default.
3. OpenSubtitles, exact file (unchanged).

Rules:
- **Position:** Napisy24 goes before OpenSubtitles because it is Polish-first, needs no account and doesn't use up the OpenSubtitles daily quota.
- **One request per video and language:** the first call returns both the subtitles and the film metadata.
- **Languages:** Napisy24 is queried for `PL` only. `nl` is ignored by the server, and `nl=en` returns Polish subtitles, so asking for `ENG` would save Polish text as `.eng`.
- **Videos under 10 MiB:** not sent (matches the official client).
- **Hashes:** computed once per video. `fh`/`fs` come from `osdb.FileHash` and are the real match key. Pass `fh` down so `osSearchHash` doesn't hash the file a second time. `md` (the NapiProjekt hash already computed) is sent too, like the official client, but the server doesn't need it.
- **Identity:** send `postVer` with napi's own version (e.g. `napi 0.8.0`) and napi's User-Agent; never `v1.99.1`. Base URL `http://napisy24.pl/run/`, overridable in config; no bootstrap call.
- **A hit (`OK-2`):** take the first subtitle entry from the ZIP (`.srt`, `.txt`, `.sub`, …; skip `.url`/`.nfo`).
  - Run the existing `plausibleLength` check before saving, because the file may be for another release.
  - Passes → `r.save` → `Source = FromN24`. The existing charset and format detection applies unchanged.
  - Fails → treat as a candidate for the synced path (phase 2), or a miss in phase 1.
- **`OK-1`:** not found, but keep the metadata (IMDb ID, title, year) for the other-release search (see Metadata). `OK-0`: not found.
- **Errors:**
  - Network errors and 5xx are retried as temporary.
  - A malformed reply or a ZIP without subtitles makes Napisy24 a miss for this video, with a warning; it doesn't fail the video. This differs from NapiProjekt on purpose: a third-party source must never block the others.
  - After 3 consecutive transport failures, Napisy24 is turned off for the rest of the run, the way `osOff` works for OpenSubtitles.
- **Metadata:** if Napisy24 knows the film (`imdb`, `title`, `year`) but has no subtitles, keep it. When NapiProjekt's `MovieInfo` has nothing, `similarQuery` can use the IMDb ID for the other-release search. This is optional: phase 2.
- **Sync reference (phase 2):** `findReference` may also try a Napisy24 exact match in the other language, after the NapiProjekt one.

## 4. Changes by package

### `internal/n24` (new)
- `hash.go`:
  - `Encode(s string) string` and `Decode(string) string`, the field encoding. The ANSI code page is cp1250, using `x/text`, which is already a dependency.
  - `Hashes{FH, MD string; Size int64}` built from the existing helpers.
- `client.go`:
  - `Client{BaseURL, Version, HTTP}` and `NewClient`. `BaseURL` defaults to `http://napisy24.pl/run/`, and `Version` is napi's version, sent as `postVer`.
  - `Check(ctx, Hashes, fileName) (*Result, error)` posts the encoded multipart form to `CheckSub2.php`.
- `reply.go`: `parseReply(body) (*Result, error)`.
  - Splits off the status, reads the header up to `||` and opens the ZIP with `archive/zip` (from a `bytes.Reader`; the cap is 16 MiB, as for NapiProjekt).
  - Returns `Result{Status, Title, Year, IMDbID, NapisID, Translator, Content []byte, FileName}`.
- **Errors:**
  - `ErrNotFound` covers `OK-0`, `OK-1` and empty ZIPs. On `OK-1`, the metadata is still returned together with the error.
  - Temporary failures use `*napi.TemporaryError`, so `Runner.retry` handles them unchanged. Moving `TemporaryError` to a small shared package is fine too, but isn't required.

### `internal/batch`
- `Napisy24` interface: `Check(ctx, n24.Hashes, name, lang) (*n24.Result, error)`, plus the field `Runner.N24 Napisy24` (nil when disabled).
- `NewRunner` creates `n24.NewClient` when `cfg.Napisy24.Enabled`.
- `StepN24 Step = "n24"` and `FromN24 Source = "napisy24"`.
- `process`:
  - Napisy24 is tried after the NapiProjekt miss and before OpenSubtitles.
  - `fh` is computed lazily, once, and shared with `osSearchHash`.
- The "turned off for the rest of the run" state copies the `osMu`/`osOff` pattern.
- `Summarize` needs no change: `FromN24` is a plain download, not a sync.

### `internal/config`
New config block:
```json
"napisy24": { "enabled": true }
```
- `Enabled` defaults to `true`.
- Room for later: `"endpoint"` to override the URL, and `"username"`/`"password"` if uploading or notifications are ever wanted. Neither is needed for searching.

### `internal/app`, `internal/gui`
- **CLI/report:** `app.Describe` shows `[Napisy24]` for `FromN24`.
- **Card:** `panel.go` shows the step label "Szukam w Napisy24", "Pobrano napisy z Napisy24 (PL)." in the summary, and "Pobrano z Napisy24 (PL)" on each file's line.
- **Settings window** (`gui/settings.go`, `web/app.js`): a "Napisy24" checkbox.

### `cmd/napi`
- `napi hash` also prints the moviehash and size that Napisy24 is queried with.
- No new flags. Napisy24 is switched off with `"napisy24": {"enabled": false}`.

### `README.md`
- **Intro:** list Napisy24 among the sources.
- **How it works:** add Napisy24 as step 2.
- **Package table:** add `internal/n24`.
- **Credits:** add Napisy24 with the same "not affiliated, respect their terms" line.

## 5. Tests

- **`n24`, encoding:**
  - Round trip.
  - A fixed vector worked out from the decompiled routine.
  - Non-ASCII file names in cp1250.
- **`n24`, reply parsing:**
  - `OK-2` with header and ZIP.
  - `OK-0`.
  - `OK-1` gives `ErrNotFound` with metadata.
  - Header without `||`.
  - A ZIP with no subtitle file.
  - A ZIP with several files: the subtitle file is picked over the `.nfo`.
  - HTML entity `&#x27;` in the title.
- **`n24`, client:** `httptest` server for `CheckSub2.php`. Assert the multipart fields, the encoding, and that a 5xx gives a `TemporaryError`. Use the real replies saved by the probe (trimmed) as fixtures for `OK-0`/`OK-1`/`OK-2`/`OK-2i`.
- **`batch`:** extend the fakes:
  - NapiProjekt miss + Napisy24 hit → `FromN24`, and OpenSubtitles is never called.
  - Napisy24 error → OpenSubtitles still runs.
  - Napisy24 disabled → identical to today.
  - Files under 10 MiB never reach Napisy24.
- **Live:** `NAPI_LIVE=1`, like `napi.TestLive`. Check one known release and confirm a hit decodes to subtitles.

## 6. Open questions

Resolved by the 2026-11-28 probe (§2.1):
- **Endpoint:** `CheckSub2.php`, encoded fields, no login, own `postVer`. `CheckSubAgent.php` needs agent credentials.
- **Status codes:** `OK-0`, `OK-1`, `OK-2`, plus the `i` suffix.
- **Media-info request:** can be ignored; the subtitles arrive anyway.
- **Charset:** UTF-8 BOM or cp1250, both handled by `subs.Decode`.

Still open:
1. **Terms and rate:** does Napisy24 publish rules for third-party clients? Keep the 200 ms gap; credit them in the README. Consider asking Napisy24 for agent credentials, which would allow honest identification through `CheckSubAgent.php`.
2. **Banner cue:** strip the ".:: Napisy24.pl - Wprost od tłumaczy ::." banner, or keep it as the site intends? Default: keep it.
3. **`n24pref`:** worth sending `n24pref=1` (prefer Napisy24 translators)? Not probed.
4. **https:** check whether `https://napisy24.pl/run/CheckSub2.php` works, and prefer it if so.

## 7. Delivery

- **Phase 0:** done 2026-11-28 (`scripts/n24probe.py`, §2.1).
- **Phase 1:**
  - `internal/n24` with its tests;
  - pipeline integration, config and UI strings;
  - README.

  Done when `go test ./...` passes, the live test passes, and a real file with Napisy24-only subtitles is downloaded through the Explorer menu.
- **Phase 2 (optional):**
  - Napisy24 metadata feeds the other-release search;
  - Napisy24 as a sync reference;
  - `napi search` lists Napisy24 hits.
