// Command elfcheck inspects executables for the pre-deployment tests (build
// tool, runs on the build machine):
//
//	elfcheck FILE...
//
// It prints one line of key=value pairs per file: ELF class, byte order,
// machine, whether the file is statically linked (no interpreter, no shared
// library), and for 32-bit ARM the CPU architecture, FPU and float ABI
// recorded in the build attributes.
package main

import (
	"debug/elf"
	"encoding/binary"
	"fmt"
	"os"
	"strings"
)

var cpuArch = map[uint64]string{0: "pre-v4", 1: "v4", 2: "v4T", 3: "v5T", 4: "v5TE", 5: "v5TEJ", 6: "v6", 7: "v6KZ", 8: "v6T2", 9: "v6K", 10: "v7", 11: "v6-M", 12: "v6S-M", 13: "v7E-M", 14: "v8"}
var fpArch = map[uint64]string{0: "none", 1: "VFPv1", 2: "VFPv2", 3: "VFPv3", 4: "VFPv3-D16", 5: "VFPv4", 6: "VFPv4-D16", 7: "FPv8", 8: "FPv8-D16"}

func uleb(b []byte) (uint64, []byte) {
	var v uint64
	var shift uint
	for len(b) > 0 {
		c := b[0]
		b = b[1:]
		v |= uint64(c&0x7f) << shift
		if c&0x80 == 0 {
			break
		}
		shift += 7
	}
	return v, b
}

// armAttributes reads Tag_CPU_arch (6), Tag_FP_arch (10) and
// Tag_ABI_VFP_args (28) from the .ARM.attributes section.
func armAttributes(data []byte) map[uint64]uint64 {
	out := map[uint64]uint64{}
	if len(data) < 1 || data[0] != 'A' {
		return out
	}
	data = data[1:]
	for len(data) > 4 {
		size := int(binary.LittleEndian.Uint32(data))
		if size < 4 || size > len(data) {
			break
		}
		sub := data[4:size]
		data = data[size:]
		end := strings.IndexByte(string(sub), 0)
		if end < 0 || string(sub[:end]) != "aeabi" {
			continue
		}
		sub = sub[end+1:]
		for len(sub) > 5 {
			tag := sub[0]
			n := int(binary.LittleEndian.Uint32(sub[1:]))
			if n < 5 || n > len(sub) {
				break
			}
			body := sub[5:n]
			sub = sub[n:]
			if tag != 1 { // file attributes only
				continue
			}
			for len(body) > 0 {
				var t, v uint64
				t, body = uleb(body)
				isString := t == 4 || t == 5 || t == 67 || (t > 32 && t%2 == 1)
				switch {
				case t == 32: // compatibility: number + string
					_, body = uleb(body)
					fallthrough
				case isString:
					i := strings.IndexByte(string(body), 0)
					if i < 0 {
						body = nil
					} else {
						body = body[i+1:]
					}
				default:
					v, body = uleb(body)
					out[t] = v
				}
			}
		}
	}
	return out
}

func inspect(path string) (string, error) {
	f, err := elf.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	interp := "none"
	dynamic := false
	for _, p := range f.Progs {
		switch p.Type {
		case elf.PT_INTERP:
			buf := make([]byte, p.Filesz)
			_, _ = p.ReadAt(buf, 0)
			interp = strings.TrimRight(string(buf), "\x00")
		case elf.PT_DYNAMIC:
			dynamic = true
		}
	}
	needed := "none"
	if libs, err := f.ImportedLibraries(); err == nil && len(libs) > 0 {
		needed = strings.Join(libs, ",")
	}
	static := "yes"
	if interp != "none" || needed != "none" {
		static = "no"
	}
	line := fmt.Sprintf("file=%s class=%s endian=%s machine=%s type=%s interp=%s needed=%s dynamic_segment=%v static=%s",
		path, strings.TrimPrefix(f.Class.String(), "ELFCLASS"), map[bool]string{true: "little", false: "big"}[f.ByteOrder == binary.LittleEndian],
		strings.TrimPrefix(f.Machine.String(), "EM_"), strings.TrimPrefix(f.Type.String(), "ET_"), interp, needed, dynamic, static)
	if f.Machine == elf.EM_ARM {
		cpu, fpu, float := "unrecorded", "unrecorded", "unrecorded"
		if sec := f.Section(".ARM.attributes"); sec != nil {
			if data, err := sec.Data(); err == nil {
				attrs := armAttributes(data)
				if v, ok := attrs[6]; ok {
					cpu = cpuArch[v]
				}
				if v, ok := attrs[10]; ok {
					fpu = fpArch[v]
				}
				float = "soft"
				if attrs[28] == 1 {
					float = "hard"
				}
			}
		}
		line += fmt.Sprintf(" cpu_arch=%s fpu=%s float_abi=%s", cpu, fpu, float)
	}
	return line, nil
}

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: elfcheck FILE...")
		os.Exit(64)
	}
	rc := 0
	for _, path := range os.Args[1:] {
		line, err := inspect(path)
		if err != nil {
			fmt.Printf("file=%s error=%q\n", path, err.Error())
			rc = 1
			continue
		}
		fmt.Println(line)
	}
	os.Exit(rc)
}
