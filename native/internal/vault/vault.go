// Package vault keeps the pictures of a locked folder of the gallery.
//
// A locked folder holds a header (vault.json) and one file for every
// picture (*.rosp). Nothing in them can be read without the password of the
// folder: not on the device, not on the computer the pictures came from, and
// not by whoever copies the files. The names of the pictures are inside
// the files; the files themselves have names that say nothing.
//
// The password is turned into a key with PBKDF2-HMAC-SHA256 (Header.Iter
// rounds, a random salt). That key only unwraps the key of the folder, a
// random one, with which every picture is sealed (AES-256-GCM): another
// password re-wraps that key and leaves the pictures as they are.
//
// How much a password protects depends on the password alone: a short one
// of digits can be found by trying them all, whatever is done here.
//
// The same file is part of the dashboard (on the computer) and of ReaderOS
// (on the device). Keep the two copies alike.
package vault

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
)

const (
	HeaderName  = "vault.json" // the file that makes a folder a locked one
	Ext         = ".rosp"      // a picture of a locked folder
	DefaultIter = 250000       // a few seconds on the device
	MinPassword = 6

	format  = "readeros-locked-folder"
	kdfName = "pbkdf2-sha256"
	magic   = "ROSP1\n"
	idLen   = 16
)

// The parts of a picture file, each sealed on its own: the device reads the
// small ones and never the picture as it came.
const (
	Meta     = iota // JSON: Info
	Thumb           // a gray JPEG in the shape of a cover
	Screen          // a gray JPEG that fits the screen of the device
	Original        // the file as it was added
	parts
)

var (
	ErrPassword = errors.New("vault: wrong password")
	ErrDamaged  = errors.New("vault: the file is damaged or belongs to another folder")
)

// Key is the key of a locked folder. It exists in memory only.
type Key [32]byte

// Header is vault.json.
type Header struct {
	Format  string `json:"format"`
	Version int    `json:"version"`
	KDF     string `json:"kdf"`
	Iter    int    `json:"iter"`
	Salt    string `json:"salt"`
	Wrap    string `json:"wrap"` // the key of the folder, sealed with the key the password gives
}

// Info is what a picture file says about its picture.
type Info struct {
	Name string `json:"name"` // the name of the file that was added, with its extension
	Size int64  `json:"size"` // of that file
}

func seal(key []byte, plain, aad []byte) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	return gcm.Seal(nonce, nonce, plain, aad), nil
}

func unseal(key []byte, sealed, aad []byte) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	if len(sealed) < gcm.NonceSize()+gcm.Overhead() {
		return nil, ErrDamaged
	}
	return gcm.Open(nil, sealed[:gcm.NonceSize()], sealed[gcm.NonceSize():], aad)
}

func passwordKey(password string, salt []byte, iter int) ([]byte, error) {
	return pbkdf2.Key(sha256.New, password, salt, iter, 32)
}

// CheckPassword refuses a password that is too short to be one.
func CheckPassword(password string) error {
	if len([]rune(password)) < MinPassword {
		return fmt.Errorf("vault: the password needs at least %d characters", MinPassword)
	}
	return nil
}

func wrap(key Key, password string, iter int) (Header, error) {
	if err := CheckPassword(password); err != nil {
		return Header{}, err
	}
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return Header{}, err
	}
	pk, err := passwordKey(password, salt, iter)
	if err != nil {
		return Header{}, err
	}
	sealed, err := seal(pk, key[:], []byte(format))
	if err != nil {
		return Header{}, err
	}
	return Header{Format: format, Version: 1, KDF: kdfName, Iter: iter, Salt: hex.EncodeToString(salt), Wrap: hex.EncodeToString(sealed)}, nil
}

// Create makes the header of a new locked folder and its key.
func Create(password string, iter int) (Header, Key, error) {
	var key Key
	if _, err := rand.Read(key[:]); err != nil {
		return Header{}, key, err
	}
	h, err := wrap(key, password, iter)
	return h, key, err
}

// Valid reports whether the header is one this code can open.
func (h Header) Valid() bool {
	return h.Format == format && h.Version == 1 && h.KDF == kdfName && h.Iter >= 1000 && h.Iter <= 5000000 &&
		len(h.Salt) == 32 && len(h.Wrap) > 0 && len(h.Wrap) < 512
}

// Open returns the key of the folder, or ErrPassword. It takes as long as
// Iter says: seconds on the device.
func (h Header) Open(password string) (Key, error) {
	var key Key
	salt, err1 := hex.DecodeString(h.Salt)
	sealed, err2 := hex.DecodeString(h.Wrap)
	if !h.Valid() || err1 != nil || err2 != nil {
		return key, ErrDamaged
	}
	pk, err := passwordKey(password, salt, h.Iter)
	if err != nil {
		return key, err
	}
	plain, err := unseal(pk, sealed, []byte(format))
	if err != nil || len(plain) != len(key) {
		return key, ErrPassword
	}
	copy(key[:], plain)
	return key, nil
}

// WithPassword returns the header of the same folder under another
// password. The pictures stay as they are.
func (h Header) WithPassword(key Key, password string) (Header, error) {
	return wrap(key, password, h.Iter)
}

// ReadHeader reads the vault.json of a folder.
func ReadHeader(path string) (Header, error) {
	var h Header
	data, err := os.ReadFile(path)
	if err != nil {
		return h, err
	}
	if len(data) > 4096 || json.Unmarshal(data, &h) != nil || !h.Valid() {
		return h, ErrDamaged
	}
	return h, nil
}

// Bytes is the header as it is written.
func (h Header) Bytes() []byte {
	data, _ := json.MarshalIndent(h, "", "  ")
	return append(data, '\n')
}

// A picture file: the magic, a random id, the number of parts, the length
// of every sealed part, then the parts. Every part is sealed with the id and
// its place in the file, so that no part passes for another.
func aad(id []byte, part int) []byte {
	return append(append([]byte(magic), id...), byte(part))
}

// Seal makes the file of one picture.
func Seal(key Key, info Info, thumb, screen, original []byte) ([]byte, error) {
	meta, err := json.Marshal(info)
	if err != nil {
		return nil, err
	}
	id := make([]byte, idLen)
	if _, err := rand.Read(id); err != nil {
		return nil, err
	}
	return assemble(key, id, [][]byte{meta, thumb, screen, original}, nil)
}

// assemble writes a picture file. A part that is given sealed already is
// taken as it is.
func assemble(key Key, id []byte, plain, sealed [][]byte) ([]byte, error) {
	out := make([][]byte, parts)
	for i := range out {
		if sealed != nil && sealed[i] != nil {
			out[i] = sealed[i]
			continue
		}
		s, err := seal(key[:], plain[i], aad(id, i))
		if err != nil {
			return nil, err
		}
		out[i] = s
	}
	var buf bytes.Buffer
	buf.WriteString(magic)
	buf.Write(id)
	buf.WriteByte(parts)
	for _, s := range out {
		_ = binary.Write(&buf, binary.BigEndian, uint64(len(s)))
	}
	for _, s := range out {
		buf.Write(s)
	}
	return buf.Bytes(), nil
}

const headLen = len(magic) + idLen + 1 + 8*parts

// The largest part that is read into memory: the small ones are pictures of
// the size of a screen, the picture as it came may be a large photograph.
var limits = [parts]int64{1 << 20, 8 << 20, 32 << 20, 1 << 30}

// head reads the beginning of a picture file: its id and where its parts
// lie.
func head(r io.ReaderAt) (id []byte, off, size [parts]int64, err error) {
	buf := make([]byte, headLen)
	if _, err = r.ReadAt(buf, 0); err != nil || string(buf[:len(magic)]) != magic || buf[len(magic)+idLen] != parts {
		return nil, off, size, ErrDamaged
	}
	id = buf[len(magic) : len(magic)+idLen]
	at := int64(headLen)
	for i := 0; i < parts; i++ {
		n := binary.BigEndian.Uint64(buf[len(magic)+idLen+1+8*i:])
		if n > uint64(limits[i])+64 {
			return nil, off, size, ErrDamaged
		}
		off[i], size[i] = at, int64(n)
		at += int64(n)
	}
	return id, off, size, nil
}

// Part reads one part of a picture file.
func Part(r io.ReaderAt, key Key, part int) ([]byte, error) {
	if part < 0 || part >= parts {
		return nil, ErrDamaged
	}
	id, off, size, err := head(r)
	if err != nil {
		return nil, err
	}
	sealed := make([]byte, size[part])
	if _, err := r.ReadAt(sealed, off[part]); err != nil {
		return nil, ErrDamaged
	}
	plain, err := unseal(key[:], sealed, aad(id, part))
	if err != nil {
		return nil, ErrDamaged
	}
	return plain, nil
}

// PartOf reads one part of the picture file at path.
func PartOf(path string, key Key, part int) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return Part(f, key, part)
}

// InfoOf reads what the picture file at path says about its picture.
func InfoOf(path string, key Key) (Info, error) {
	var info Info
	data, err := PartOf(path, key, Meta)
	if err != nil {
		return info, err
	}
	if json.Unmarshal(data, &info) != nil {
		return info, ErrDamaged
	}
	return info, nil
}

// Rename returns the picture file at path with another name inside it. The
// pictures in it are not opened.
func Rename(path string, key Key, name string) ([]byte, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	r := bytes.NewReader(data)
	id, off, size, err := head(r)
	if err != nil {
		return nil, err
	}
	var info Info
	old, err := Part(r, key, Meta)
	if err != nil || json.Unmarshal(old, &info) != nil {
		return nil, ErrDamaged
	}
	info.Name = name
	meta, _ := json.Marshal(info)
	sealed := make([][]byte, parts)
	for i := Thumb; i < parts; i++ {
		if off[i]+size[i] > int64(len(data)) {
			return nil, ErrDamaged
		}
		sealed[i] = data[off[i] : off[i]+size[i]]
	}
	return assemble(key, id, [][]byte{meta, nil, nil, nil}, sealed)
}

// NewName is a file name for a picture of a locked folder: it says nothing
// about the picture.
func NewName() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b) + Ext
}
