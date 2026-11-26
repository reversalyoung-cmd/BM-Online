# BM-online

![](images/image1.png)

BM-online is a terminal music player written in Go. It builds on [BM](https://github.com/zyoung11/BM) and adds streaming and downloading from NetEase Cloud Music. Local songs and online songs share one playlist.

## Features

### Audio playback

- Plays FLAC, MP3, WAV and OGG files
- Play, pause, seek forward 5 seconds, seek backward 5 seconds
- Logarithmic volume curve with fine control
- Playback speed from 0.1x to 4.0x
- Speaker sample rate switches for every song
- Gapless playback

### Online playback

![](images/image2.png)

- Tree browser with a preview column, browsed exactly like the library
- Every row starts with a type icon: `❤` liked songs, `✦` account folder, `☰` playlist, `☀` daily recommendations, `⚑` personal radar, `⌂` local music, `♫` song, `✉` QR code login, `✕` log out
- QR code login, session stored in `~/.config/BM-online/ncm_cookie.json`
- Playlist info lives in flat text indexes: the tree and the previews read them without a network wait
- Entering a playlist folder replaces the whole playlist with that folder's songs
- `space` adds songs to the playlist, `enter` never plays a song
- A 128 kbps copy starts playback at once, the highest quality downloads in the background and takes over at the same position
- The first program start after a boot caches every daily recommend cover
- The next song downloads in the background on every song change
- Songs support red heart
- Press `d` on a song list to save songs into the music library

### Terminal UI

- Responsive layout that adapts to the terminal size
- Album art over Kitty, Sixel and iTerm2 image protocols
- UI colors extracted from the album art
- 4 pages: Player, PlayList, Online, Library
- File browser similar to [yazi](https://github.com/sxyazi/yazi)
- Plain text layout inside tmux, zellij and GNU screen
- Press `?` for the full shortcut list
- Quit confirmation before the program exits

### Library management

- Multi-column directory navigation with the full path in the status bar
- 3 sort modes: name order, modified time newest first, selected first
- 5 song name display styles, set separately for Library and PlayList
- Fuzzy search in Chinese and English
- Dynamic playlist
- Corrupted files get marked automatically

### System integration

- MPRIS2 interface on the bus `org.mpris.MediaPlayer2.bm_online`
- Desktop notification on song change
- System media keys
- Settings and state save automatically

### Configuration

- Every shortcut is configurable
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

1. Press `3` to open the Online page.
2. Move to `✉ 扫码登录` with `k` and `j`.
3. Press `enter`. The program draws a QR code.
4. Scan it with the NetEase Cloud Music app and confirm on the phone.
5. Press `esc` to return to the tree.

Note: after the login the root level shows a folder named after the account, holding every playlist of that account.

### Browse and play

Tree structure:

```text
Online
├── liked songs/
├── account-name/
│   ├── playlist A/
│   └── ...
├── daily recommendations/
├── personal radar/
├── local music/
└── QR code login
```

1. Press `3` to open the Online page.
2. Move to a playlist folder with `k` and `j`, then press `enter`. The program replaces the whole playlist with the songs of that folder and opens the song rows.
3. Press `2` to open the PlayList page.
4. Move to a song and press `enter`. A missing file downloads first.

Note: the preview column on the right shows the folder under the cursor. Playlist info reads the local text index, so a folder you already opened switches and previews without a network wait.

Note: the playlist stores target paths, so a file can be missing. The program downloads it on the first play and prefetches the next song while one plays.

### Download online songs into the library

1. Press `space` to add songs to the playlist.
2. Press `d`. The program saves the song under the cursor into the music library directory.

Note: with the cursor off a song, `d` downloads the songs of the level that sit in the playlist. File names follow `name_format`, and the files carry title, artist, album and cover art.

## Configuration

The configuration file lives at `~/.config/BM-online/config.toml` and gets created on first run.

### Online settings

The `[online]` section:

| Key | Default | Description |
| --- | --- | --- |
| `cache_size` | 20 | Number of cached songs |
| `name_format` | `artist - title` | Download file name format, `title - artist` also works |
| `radar_playlist_id` | 3136952023 | Personal radar playlist id, 0 means not configured |

### Default page

Values of `default_page`:

| Value | Page |
| --- | --- |
| 0 | Player |
| 1 | PlayList |
| 2 | Online |
| 3 | Library |
| 4 | memory (the page from the last session) |

### Key bindings

The configuration file supports full key remapping with a single key or a list of keys. See the generated default configuration file for details.

### Icons

Player UI icons configure in the `[icons]` section. Named icon sets per terminal are supported, and `icons = "auto"` picks one automatically.

## Cache

Online songs download into `~/.cache/BM-online/online/`. Playlist indexes and cover images live in `~/.cache/BM-online/index/`.

File names:

- highest quality: `online/artist - title.flac`
- prebuffer copy: `online/low/artist - title.mp3`, removed once the highest quality takes over
- songs sharing one display name get a `[song id]` suffix so they never overwrite each other

Eviction rules:

1. When the cache holds more songs than `cache_size`, the program deletes the least recently used file.
2. Files in the playlist or the playing file stay.
3. The file that just finished downloading stays.

Note: protected files push the real cache size above `cache_size`.

## Shortcuts

### Global

| Key | Action |
|------|------|
| `ESC` | Step outward, quit when there is nowhere to go |
| `TAB` | Cycle through pages |
| `1` | Switch to the Player page |
| `2` | Switch to the PlayList page |
| `3` | Switch to the Online page |
| `4` | Switch to the Library page |
| `?` | Show the shortcut help |

### Online page

| Key | Action |
|------|------|
| `K` / `W` / `↑` | Navigate up |
| `J` / `S` / `↓` | Navigate down |
| `Enter` | Enter the folder or run the entry |
| `H` / `←` | Step outward one level |
| `Space` | Add to or remove from the playlist |
| `E` | Toggle selection of all songs |
| `D` | Download the selected songs into the library |
| `L` | Red heart the current song |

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
| `N` | Toggle desktop notifications |
| `Backspace` | Reset volume and speed |

### Library page

| Key | Action |
|------|------|
| `K` / `W` / `↑` | Navigate up |
| `J` / `S` / `↓` | Navigate down |
| `L` / `D` / `→` | Enter directory |
| `H` / `A` / `←` | Exit directory |
| `Space` | Toggle selection of the current item |
| `E` | Toggle selection of all items |
| `F` / `/` | Enter search mode |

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
| `Enter` | Confirm the search |
| `ESC` | Exit search |
| `Backspace` | Delete a search character |

## Cover art

### Cover source order

1. Cover art embedded in the audio file
2. An image file in the same folder, files named with `cover`, `folder` or `album` come first
3. The default cover at `~/.config/BM-online/default.jpg`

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
