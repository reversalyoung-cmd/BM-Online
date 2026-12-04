# BM-online

![](images/image1.png)

BM-online is a terminal music player written in Go. It builds on [BM](https://github.com/zyoung11/BM) and adds streaming from NetEase Cloud Music. Local songs and online songs share one playlist.

## Features

### Audio playback

- Plays FLAC, MP3, WAV and OGG files
- Play, pause, seek forward 5 seconds, seek backward 5 seconds
- Logarithmic volume curve with fine control
- Playback speed from 0.1x to 4.0x
- Speaker sample rate switches for every song
- Gapless playback. MP3 files get the encoder delay and the end padding trimmed
- Local files decode in the background, so switching songs never freezes the interface
- Playback errors show up as system notifications; the broken song is skipped automatically

### Media library

![](images/image2.png)

- One tree holds the online catalog and the local music browsing, with a preview column
- Tree columns take the width their content needs: the root column takes the width of its names up to `root_column_width`, every other column starts at `nav_column_width`
- The playlist list may grow to a third of the screen and the current column to half of it. The column group may reach three quarters of the screen on the browsing pages and stops at the middle on the search screen
- The preview column takes its content width and leaves the rest of the row blank
- The search screen picker freezes its column widths when it opens, so adding a song never moves the target column; only a window resize measures them again
- Rows start with a type icon: `●` liked songs, `●` daily recommendations, `●` personal radar, `●` my music, folders and artists, `☰` playlist, `●` a playlist the account cannot modify, `☰` album, `●` local music, `♪` song, `●` search category, `●` QR code login, `✕` log out. Every glyph has display width one and the same visual weight. Folder rows in Local Music carry no icon and no leading spaces: the name starts at the row edge, like the folders of the original BM
- Every list row keeps two blank cells past the name and the cursor highlight covers them too, so the highlight looks the same on every row. Long names cut early and a name that fits a narrow column is never dropped
- `.` cycles to the cover card mode and the tree columns draw three-row cover cards: a playlist row uses the playlist cover, a song row the song cover and a local row the embedded or the folder cover. The root column keeps text rows and the preview children draw dimmed cards
- In the offline mode the media library page matches the media library page of the original BM:
  - The title is Library. The footer shows `Path: <library name>/<relative path>`, and `Sort: …` or `Name: …` right after a switch.
  - Row prefixes: `▸ name/` for a directory, two spaces for a file, `✓ name` for a selected row and for a directory holding a selected song. No type icons and no column dividers.
  - Columns take the width their names need. Deeper levels fold the leftmost column once the current one reaches the middle of the screen. The preview takes the next slot.
  - `enter`, `ctrl+e`, `y`, `t`, `alt+h` and `alt+x` do nothing.
  - `space` selects a row and moves one row down. When nothing is playing, the selection starts playing at once, a random one while shuffle mode is active or remembered.
  - `e` selects the whole level, songs inside subdirectories and the account playlists under My Music included.
  - `/` searches the whole music library. Directory results come first, capped by `max_search_dirs`, and a separator line sits between the two groups. `l`, `d` and `→` enter a directory result. `esc` clears the search. The music library root never appears among the directory results.
  - `.` cycles to the cover card mode: songs become three-row cards, the cover on the left, the title on the right top and the artist with the album below. In the search results the folder cards sit above the separator and the song cards below. Cards render ahead of the scroll. Inside terminal multiplexers the mode stays out of the cycle and the rows fall back to the default display.

The PlayList draws the same cover cards as the offline media library. Online songs take their covers from the online cover cache. A late cover drops the cached card and repaints. The card takes the wider of its two text lines with `card_text_width` as the minimum, so a long name keeps its room.
  - The lyric panel is hidden. It comes back with its saved switch when the session returns online.
- When the network returns, a confirmation box asks before the session goes back online. Going offline archives the playlist and the playing song, then clears the player page and the playlist. Playing local songs from the Media tab during the offline session takes the session over and drops the archive. When the network returns, a valid archive restores the playlist and plays the archived song from the start; a dropped archive continues the offline playlist. The archive lives in `offline_archive` inside `storage.json`, so it survives a restart during the offline session.
- Back out one level and enter again and the rows, the order, the cursor and the scroll position all come back, and the preview column with them, like the original BM
- QR code login, session stored in `~/.config/BM-online/ncm_cookie.json`
- Playlist info lives in flat text indexes: the tree and the previews read them without a network wait
- `enter` runs the row: a song joins the playlist and plays, a playlist folder replaces the whole playlist and starts playing without opening the song list. In shuffle mode the starting song is picked at random
- `L`, `D` and `→` enter a layer without replacing the playlist
- `space` adds a song to the playlist and moves one row down, so holding it builds the list row after row. A song already inside stays; folder rows toggle their whole content. When nothing is playing, the added songs start playing at once, a random one in shuffle mode. A song already playing keeps playing and is not interrupted
- Collecting the songs of a directory row and rescanning the local levels run in the background, so the switch lands a moment later and the keys never stall
- Online songs stream over HTTP byte ranges and never touch the disk. Several range requests buffer one song from different points at the same time and a seek re-anchors them
- A fetch attempt aborts 10 seconds after the last received byte, so a dead connection moves playback to the next song. The playing song keeps the bandwidth: prefetching streams pause while its buffer is thin
- An underrun buffers silently and playback resumes after 2 seconds of audio, so a thin network shows a pause instead of a stutter
- The audio device locks to the sample rate of the first song and later songs resample to it, so song switches never reopen the device
- Hovering a song or a playlist warms about 4 MB of its stream in the background; pressing play starts almost at once
- A song switch silences the current track at once, so every press answers immediately while the next stream opens. Repeat presses switch one song each
- Desktop notifications collapse to the last song of a burst, so a long press notifies once
- Removing songs from the playlist mutes at once and one switch answers the whole cancel burst. The shuffle pick runs after the burst
- A network failure keeps loading the same song and resumes where it stopped: no error popup, no skip, the request restarts 3 seconds later
- A playback stall revives itself: a position that does not move for 10 seconds seeks again, and if it still stays it rebuilds the whole song, so playback never stays silent forever
- Error notifications collapse like the song changes, so a skip storm pops one notification with the count and the last message
- `/` searches: on the root level it opens the online search screen; on every other level it filters that level in place and only the matching rows stay visible
- The filter box sits on the last row and matches while you type. `left` and `right` move the caret inside the input. `enter` and `esc` both close it and keep the filter; the next `esc` clears the filter
- The online search screen takes a query on `enter`. The left column lists the five scopes: songs, artists, albums, playlists and lyrics. The right column follows the cursor with that scope's results, with no row limit
- `.` cycles to the cover card mode: result rows become three-row cards, the cover on the left, the name on the top and the secondary text below. Song, album, artist and playlist rows each use their own cover and the preview children draw dimmed cards. A missing cover keeps the card slot blank until it lands and never shows the default cover. Press `.` again to fall back to the text rows. Inside terminal multiplexers the mode stays out of the cycle
- One search fetches the scope under the cursor alone, one request at a time and 30 rows per page, and the cursor near the end fetches the next page. Moving the scope cursor searches that group. The same query reuses the results at once
- A query that is a NetEase share link or a plain numeric ID opens its entity at once: an album opens its tracks, an artist opens its album list, and everything else searches by ID
- A failed fetch retries every 3 seconds and the status bar reports the failure only after 20 seconds of trying. The first landed rows repaint the preview at once
- On the online search screen `/` and `f` reopen the input with the current query. The back keys only step out of a result category and stop at the scope column
- `enter` starts the entry under the cursor: a song joins the playlist and plays, and a playlist or an album replaces the playlist and starts playing
- The screen stays on the search page after a start and the status bar shows what started playing, so one goes on trying songs without switching pages
- The playing song is red in the search results, the same rule as the PlayList page
- A page switch away and back keeps the search screen: only the input box closes and the query and the results stay
- On the online search screen `ctrl+e`, `shift+e`, `alt+x` or `ctrl+y` opens the media library tree. The tree sits to the right of the results, and the picker selects the result under the cursor and puts it in the clipboard
- `enter` lands the selection on the target under the cursor. A playlist row or level takes it in and a local directory row or level downloads it, while a playlist, an album or an artist opens a folder of its own name there
- `p` lands the result on the target under the cursor too. A song pastes from the clipboard and an album, an artist or a playlist commits by the `enter` rules. A row copied inside the picker pastes instead
- An artist result is editable too: its hot songs take part in adding, downloading and playlist creation like album tracks
- An album or an artist landing on the account playlist list creates a playlist of its own name there and fills it with its songs
- `Shift+D` or `Z` deletes an album row or a favorited playlist row in the search results. The delete runs as an unsubscribe against NetEase and every delete asks for confirmation first
- `e` creates a new row in the edit mode: on a local directory row the folder lands in that directory, on a local level in that level, and on the playlist list a playlist
- `esc` closes the tree and puts the cursor back on the search result. The left key on the picker root closes it too
- The picker stays in sync with the edit mode: it draws the same cover cards and the `,` sort key and the `.` display key work there too
- `ctrl+c` force closes the search page and `tab` closes it before it switches away, leaving no search state behind
- The first program start after a boot caches every daily recommend cover
- Cover downloads run by priority: the playing song first, upcoming songs next and the daily batch last
- A lyric panel on the player page, toggled with `Y` and remembered across runs. Synced lines follow the playback position. The current line keeps its translation first and the surrounding lines fill the rest by importance. Rows follow a fixed brightness ladder scaled from the cover color: the current original, its translation at 75 percent, the context originals at 40 percent and the context translations at 30 percent, so the pair of the current line highlights together and the tiers stay apart on every terminal. Translations can be hidden with `T`, appear in the Chinese interface only, and lyrics are cached under the index directory. A track without lyrics and an instrumental one hide the panel, so the page falls back to the song info; the panel returns by itself with the next track that has words, and `Y` forces it open for the current track. In the wide layout the lyric block drops one row as a whole and keeps its place when the cover is too short for the drop

### Terminal UI

- Logs land in `~/.cache/BM-online/bm-online.log`. Once the interface starts, logs go to the file only and never cover the screen; user-facing errors use desktop notifications

- Responsive layout that adapts to the terminal size
- Column dividers and a scrollbar in the yazi border style
- Album art over Kitty, Sixel and iTerm2 image protocols
- UI colors extracted from the album art
- 3 pages: Player, PlayList, Media
- File browser similar to [yazi](https://github.com/sxyazi/yazi)
- Plain text layout inside tmux, zellij and GNU screen
- Press `?` for the full shortcut list
- Quit confirmation before the program exits

### Browsing

- Multi-column directory navigation with the full path in the status bar
- 3 sort modes: name order, modified time newest first, selected first
- Local levels cycle the sort mode and remember it across runs. Online levels switch between their own track order and name order with the sort key and fall back to the track order on the next entry. Only the current level re-sorts
- 6 song name display styles, set separately for Media and PlayList. The cover card mode draws cover art rows on the Media page and the PlayList
- Fuzzy search in Chinese and English
- Dynamic playlist
- A playlist edit mode: a yazi style three column screen that cuts, copies, pastes and deletes playlists and songs
- Corrupted files get marked automatically

### System integration

- MPRIS2 interface on the bus `org.mpris.MediaPlayer2.bm_online`
- Desktop notification on song change
- System media keys
- Settings and state save automatically

### Configuration

- Every shortcut is configurable
- Interface texts come in Chinese, English, Japanese, Korean, Russian, French and German. `help_language` defaults to `auto` and matches the system locale
- Quit confirmation toggles per page
- Repeat one, repeat all and sliding window shuffle
- Sort mode and name display mode can be remembered
- Default page and page memory are configurable
- Image protocol detects automatically or sets manually
- Player icons configure per terminal

## Install

Prerequisites:

- Go 1.26.3 or newer

Steps:

1. Get the source code of this project.

2. Build.

   ```bash
   go build -ldflags="-s -w" .
   ```

3. Put `bm-online` into a directory on `PATH`.

   ```bash
   sudo cp bm-online /usr/local/bin/
   ```

## Usage

### Basic commands

```bash
# Start the player with a music library directory
bm-online /path/to/music/library

# Play one song from the library
bm-online /path/to/song.flac

# Start the player and pick a directory interactively
bm-online

# Show help
bm-online help

# Show the version
bm-online --version
```

### QR code login

1. Press `3` to open the Media page.
2. Move to `● 扫码登录` with `k` and `j`.
3. Press `enter`. The program draws a QR code.
4. Scan it with the NetEase Cloud Music app and confirm on the phone.
5. Press `esc` to return to the tree.

Note: after the login the root level shows a folder named after the account, holding every playlist of that account.

### Browse and play

Tree structure:

```text
Media
├── liked songs ›
├── my music ›
│   ├── playlist A ›
│   └── ...
├── daily recommendations ›
├── local music ›
├── personal radar ›
└── QR code login
```

1. Press `3` to open the Media page.
2. Move to a playlist folder with `k` and `j`, then press `enter`. The program replaces the whole playlist with the songs of that folder and starts playing on the player page: the first song, or a random one in shuffle mode. The song list stays closed; open it with `L`, `D` or `→`.
3. Press `enter` on a song row. The song joins the playlist and starts streaming.
4. Press `2` to open the PlayList page.

Note: the preview column on the right shows the folder under the cursor. Playlist info reads the local text index, so a folder you already opened switches and previews without a network wait.

Note: the playlist stores placeholder paths for online songs. Playback resolves the song URL on demand and streams it. When the network stalls, the sound pauses.

Note: the network notice follows the audible silence, so a blip the buffer absorbs never pops. One outage pops once and the next notice waits for a healthy stretch of playback. `network_notice_silence_ms` and `network_notice_recovery_ms` tune the threshold and the recovery time.

## Configuration

The configuration file lives at `~/.config/BM-online/config.toml` and gets created on first run.

### Online settings

The `[online]` section:

| Key | Default | Description |
| --- | --- | --- |
| `name_format` | `artist - title` | Placeholder name format for online songs, `title - artist` also works |
| `radar_playlist_id` | 3136952023 | Personal radar playlist id, 0 means not configured |

### Default page

Values of `default_page`:

| Value | Page |
| --- | --- |
| 0 | Player |
| 1 | PlayList |
| 2 | Media |
| 3 | memory (the page from the last session) |

### Key bindings

The configuration file supports full key remapping with a single key or a list of keys. See the generated default configuration file for details.

### Icons

Player UI icons and media tree icons configure in the `[icons]` section. Named icon sets per terminal are supported, and `icons = "auto"` picks one automatically.

Player keys: `play`, `pause`, `progress_filled`, `progress_empty`, `repeat_one`, `repeat_all`, `shuffle`, `notifications_on`, `notifications_off`.

Media keys: `media_song`, `media_local_root`, `media_folder`, `media_playlist`, `media_playlist_readonly`, `media_liked`, `media_daily`, `media_radar`, `media_album`, `media_account_in`, `media_account_out`, `media_search_cat`, `media_unknown`. Keep each value one column wide.

## Data storage

Online songs are never written to disk. Two kinds of data live in `~/.cache/BM-online/index/`:

- flat text indexes of the account playlists, read at startup
- cover images named by song id, `.jpg` or `.png` by content

Two maintenance rules run at startup:

- the cover cache stays inside `cover_cache_mb` megabytes, the least recently used covers are deleted beyond the limit
- playlist index files of playlists that no longer belong to the account are deleted

Playlist and history entries for online songs use placeholder paths under `~/.cache/BM-online/online/`. They name songs in memory and never resolve to files. The program deletes that directory at startup.

## Shortcuts

### Global

| Key | Action |
|------|------|
| `ESC` | Step outward, quit when there is nowhere to go |
| `TAB` | Cycle through pages |
| `1` | Switch to the Player page |
| `2` | Switch to the PlayList page |
| `3` | Switch to the Media page |
| `?` | Show the shortcut help |

### Media page

| Key | Action |
|------|------|
| `K` / `W` / `↑` | Navigate up |
| `J` / `S` / `↓` | Navigate down |
| `L` / `D` / `→` | Enter the layer under the cursor without replacing the playlist. This is how the song list of a playlist opens |
| `H` / `A` / `←` | Step outward one level |
| `Enter` | Run the entry: a song joins the playlist and plays, a playlist folder replaces the playlist and starts playing without opening the song list. Shuffle mode picks the starting song at random |
| `Space` | Add the song to the playlist and move one row down |
| `E` | Toggle selection of all items |
| `/` | Filter the current level; open the online search on the root |
| `,` | Cycle the sort mode |
| `.` | Cycle the song name display mode |
| `Ctrl+E` / `Shift+E` / `Alt+X` / `Ctrl+Y` | Open the playlist edit mode |

### Playlist edit mode

Open it from the Media page. The screen matches yazi: the left column is the parent level, the middle column is the current level and the right column shows the level below. The cursor starts in the middle column. At the root level there is no parent column: the current level sits at the left edge and the left divider is gone.

| Key | Action |
|------|------|
| `ESC` / `Ctrl+C` | Leave the playlist edit mode |
| `K` / `W` / `↑` | Navigate up |
| `J` / `S` / `↓` | Navigate down |
| `L` / `D` / `→` / `Enter` | Open the level under the cursor without playing |
| `H` / `A` / `←` | Step outward one level |
| `Space` | Mark or unmark the row under the cursor |
| `Ctrl+A` | Mark or unmark the whole level |
| `Y` | Copy the marked rows |
| `X` | Cut the marked rows |
| `P` | Paste into the current playlist |
| `Shift+D` / `Z` | Delete the marked rows |
| `,` | Toggle the sort mode |
| `.` | Toggle the song name display |
| `C` | Open the copy information prefix, the second key within 120 seconds |
| `C` `C` | Copy the song id, the path on a local row, the id on a playlist, album or artist row |
| `C` `N` | Copy the name: the song title, the file name or the folder name |
| `C` `S` | Copy the artist, the album artist on an album row |
| `C` `D` | Copy the album, the album name on an album row |
| `F` | Open the search prefix, the second key within 120 seconds |
| `F` `C` | Search the id of a song, playlist, album or artist row |
| `F` `N` | Search the song title |
| `F` `S` | Search the artist |
| `F` `D` | Search the album |

Warning: deleting local files and local directories removes them from the disk. They cannot be recovered.

Notes:

- Without marks, copy, cut and delete act on the cursor row.
- Copy information acts on the cursor row only and always writes to the system clipboard. A row without that information reports it as missing, and a system without a clipboard tool reports the tool as unavailable.
- The first exit key press cancels the copy or the search prefix; a second one leaves the edit mode.
- The search prefix leaves the edit mode only when it runs a search, opens the search screen on the matching scope and drops a kept search from an earlier visit.
- A pasted song joins the playlist. A cut paste also removes it from the source playlist.
- A playlist never pastes into a playlist and the root level accepts no paste. A playlist only pastes into `Local Music`, which downloads it.
- Local files and local directories pasted into a local directory move on a cut and hard link on a copy. Several folders share one file and a refused link falls back to a copy.
- One song downloads once. Downloading it into another folder hard links the existing file instead of fetching the bytes again.
- Online songs and playlists pasted cut into `Local Music` ask whether to copy instead.
- Cut, delete and paste do nothing on Daily Recommendations and Personal Radar.
- Cut and paste do nothing on a playlist the account cannot modify. Copy and delete stay possible. A delete runs as an unsubscribe against NetEase.
- Leaving the playlist edit mode throws the clipboard away.
- The page switch key `tab` and the direct page keys work inside the edit mode and the picker. Switching away cancels the operation first.
- Cancelling leaves the edit mode or the picker, drops the clipboard, removes the `alt+h` temporary root row and cancels the new row input.
- Inside the new row input the direct page keys type digits and `tab` switches pages. `esc` only leaves the edit mode.
- The playlists of the root level cannot be deleted.
- Every delete asks for confirmation first.
- In the cover card mode the edit columns draw cards too and the marks sit on the card.
- Every key is configurable in `[keymap.media]` and `[keymap.media.EditMode]`.

### Player page

| Key | Action |
|------|------|
| `Space` | Play / pause |
| `E` / `L` | Seek forward 5 seconds |
| `Q` / `H` | Seek backward 5 seconds |
| `W` / `↑` | Volume up |
| `S` / `↓` | Volume down |
| `X` / `K` | Speed up |
| `Z` / `J` | Slow down |
| `D` / `→` | Next song |
| `A` / `←` | Previous song |
| `R` | Cycle play mode |
| `C` | Cycle text color |
| `O` | Cycle layout mode |
| `N` | Toggle desktop notifications, network notices included |
| `Backspace` | Reset volume and speed |
| `Y` | Toggle the lyric panel |
| `T` | Toggle the lyric translation. Only while the panel is open and the interface is Chinese |
| `Alt+H` / `Alt+X` | Locate the playing song in the Media page and favorite it |

### PlayList page

| Key | Action |
|------|------|
| `K` / `W` / `↑` | Navigate up |
| `J` / `S` / `↓` | Navigate down |
| `Space` | Remove the song from the playlist |
| `Enter` | Play the selected song |
| `F` / `/` | Enter search mode |

### Search mode

| Key | Action |
|------|------|
| `Enter` | Confirm the search: the online screen submits the query, the filter box closes and keeps the filter |
| `ESC` | Close the input. The filter box keeps the filter, and the next press clears it |
| `Backspace` | Delete a search character |

## Cover art

### Cover source order

1. Cover art cached for the online song
2. Cover art embedded in the audio file
3. An image file in the same folder, files named with `cover`, `folder` or `album` come first
4. The default cover at `~/.config/BM-online/default.jpg`

The cover card mode also takes covers for directories. With `folder_cover_image` a directory prefers its own cover image. Without one the directory falls back to the embedded cover of one song, chosen by `folder_cover_mode`: 0 = name order, 1 = newest modified song, 2 = the library sort mode.

In the cover card mode an album, an artist and a playlist row each use their own cover address. The covers cache in the index cover directory under keys: the song id for a song, `al_<id>` for an album, `ar_<id>` for an artist and `pl_<id>` for a playlist. A missing cover keeps the card slot blank and never shows the default cover.

A song switch keeps the previous cover. The new cover replaces it as soon as it is ready within 3 seconds. The default cover appears only after that timeout.

### Image formats

- JPEG/JPG
- PNG

### Terminal image protocols

- Kitty: Kitty, WezTerm, Ghostty
- Sixel: terminals with Sixel support
- iTerm2: iTerm2 on macOS
- Auto: detect automatically

## MPRIS2 integration

BM-online implements MPRIS2 and supports:

- System media key control
- Playback state sync
- Seek with position feedback
- Loop and shuffle control
- Metadata delivery
- Volume and playback rate control
- Position sync
- Opening local audio files over file URIs

## Credits

- [BM](https://github.com/zyoung11/BM) — the project this one builds on
- [FNE](https://github.com/zyoung11/FNE) — source of the NetEase API and download code
- [beep](https://github.com/gopxl/beep) — Go audio playback
- [tag](https://github.com/dhowden/tag) — audio metadata reader
- [dbus](https://github.com/godbus/dbus) — D-Bus bindings
- [go-sixel](https://github.com/mattn/go-sixel) — Sixel codec
- [go-qrcode](https://github.com/skip2/go-qrcode) — QR code generation
- [go-flac](https://github.com/go-flac/go-flac) and [id3v2](https://github.com/bogem/id3v2) — metadata writing

## License

MIT
