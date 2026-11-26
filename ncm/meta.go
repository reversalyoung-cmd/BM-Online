package ncm

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/bogem/id3v2"
	"github.com/go-flac/flacpicture"
	"github.com/go-flac/go-flac"
)

// NCMFileMeta holds metadata written into downloaded audio files
type NCMFileMeta struct {
	MusicName string          `json:"musicName"`
	Album     string          `json:"album"`
	Artist    json.RawMessage `json:"artist"`
	Format    string          `json:"format"`
}

// ParseArtist extracts artist name from NCM metadata
func ParseArtist(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return "Unknown Artist"
	}

	var nested [][]string
	if err := json.Unmarshal(raw, &nested); err == nil {
		var names []string
		for _, a := range nested {
			if len(a) > 0 {
				names = append(names, a[0])
			}
		}
		return strings.Join(names, "/")
	}

	var mixed []any
	if err := json.Unmarshal(raw, &mixed); err == nil {
		var names []string
		for _, v := range mixed {
			switch val := v.(type) {
			case string:
				names = append(names, val)
			case float64:
				names = append(names, fmt.Sprintf("%.0f", val))
			}
		}
		return strings.Join(names, "/")
	}

	var single any
	if err := json.Unmarshal(raw, &single); err == nil {
		switch val := single.(type) {
		case string:
			return val
		case float64:
			return fmt.Sprintf("%.0f", val)
		}
	}

	return "Unknown Artist"
}

// buildVorbisCommentBlock creates a Vorbis Comment metadata block
func buildVorbisCommentBlock(comments [][2]string) *flac.MetaDataBlock {
	var buf bytes.Buffer
	binary.Write(&buf, binary.LittleEndian, uint32(0))
	binary.Write(&buf, binary.LittleEndian, uint32(len(comments)))
	for _, kv := range comments {
		entry := kv[0] + "=" + kv[1]
		binary.Write(&buf, binary.LittleEndian, uint32(len(entry)))
		buf.WriteString(entry)
	}
	return &flac.MetaDataBlock{
		Type: flac.VorbisComment,
		Data: buf.Bytes(),
	}
}

// EmbedFLAC embeds metadata and cover into a FLAC file
func EmbedFLAC(path string, meta *NCMFileMeta, artist string, imageData []byte) error {
	f, err := flac.ParseFile(path)
	if err != nil {
		return err
	}

	f.Meta = append(f.Meta, buildVorbisCommentBlock([][2]string{
		{"TITLE", meta.MusicName},
		{"ALBUM", meta.Album},
		{"ARTIST", artist},
	}))

	if len(imageData) > 0 {
		mimeType := "image/jpeg"
		if bytes.HasPrefix(imageData, []byte{0x89, 0x50}) {
			mimeType = "image/png"
		}
		pic, err := flacpicture.NewFromImageData(
			flacpicture.PictureTypeFrontCover, "", imageData, mimeType,
		)
		if err == nil {
			picBlock := pic.Marshal()
			f.Meta = append(f.Meta, &picBlock)
		}
	}

	return f.Save(path)
}

// EmbedMP3 embeds metadata and cover into an MP3 file
func EmbedMP3(path string, meta *NCMFileMeta, artist string, imageData []byte) error {
	tag, err := id3v2.Open(path, id3v2.Options{Parse: false})
	if err != nil {
		return err
	}
	defer tag.Close()

	tag.SetDefaultEncoding(id3v2.EncodingUTF8)
	tag.SetTitle(meta.MusicName)
	tag.SetArtist(artist)
	tag.SetAlbum(meta.Album)

	if len(imageData) > 0 {
		mimeType := "image/jpeg"
		if bytes.HasPrefix(imageData, []byte{0x89, 0x50}) {
			mimeType = "image/png"
		}
		tag.AddAttachedPicture(id3v2.PictureFrame{
			Encoding:    id3v2.EncodingUTF8,
			MimeType:    mimeType,
			PictureType: id3v2.PTFrontCover,
			Picture:     imageData,
		})
	}

	return tag.Save()
}
