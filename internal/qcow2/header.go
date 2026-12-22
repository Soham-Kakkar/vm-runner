// Package qcow2 validates disk headers before they are opened by QEMU.
package qcow2

import (
	"encoding/binary"
	"fmt"
	"os"
)

const (
	v2HeaderSize = 72
	v3HeaderSize = 104
	externalData = 1 << 2
	corrupt      = 1 << 1
	dataFileName = 0x44415441
)

// Validate rejects external file references without asking QEMU to open them.
// Header layout: https://www.qemu.org/docs/master/interop/qcow2.html
func Validate(file *os.File) error {
	info, err := file.Stat()

	if err != nil {
		return err
	}

	if !info.Mode().IsRegular() {
		return fmt.Errorf("qcow2 image must be a regular file")
	}

	var header [v3HeaderSize]byte

	if _, err := file.ReadAt(header[:v2HeaderSize], 0); err != nil {
		return fmt.Errorf("invalid or truncated qcow2 header")
	}

	if string(header[:4]) != "QFI\xfb" {
		return fmt.Errorf("uploaded image is not a qcow2 image")
	}

	version := binary.BigEndian.Uint32(header[4:8])

	if version != 2 && version != 3 {
		return fmt.Errorf("unsupported qcow2 version %d", version)
	}

	if binary.BigEndian.Uint64(header[8:16]) != 0 || binary.BigEndian.Uint32(header[16:20]) != 0 {
		return fmt.Errorf("qcow2 backing files are not allowed; upload a standalone image")
	}

	clusterBits := binary.BigEndian.Uint32(header[20:24])

	if clusterBits < 9 || clusterBits > 21 {
		return fmt.Errorf("invalid qcow2 cluster size")
	}

	clusterSize := int64(1) << clusterBits

	if info.Size() < clusterSize || binary.BigEndian.Uint64(header[24:32]) == 0 {
		return fmt.Errorf("invalid or truncated qcow2 image")
	}

	headerSize := int64(v2HeaderSize)

	if version == 3 {
		if _, err := file.ReadAt(header[v2HeaderSize:], v2HeaderSize); err != nil {
			return fmt.Errorf("truncated qcow2 version 3 header")
		}

		features := binary.BigEndian.Uint64(header[72:80])
		autoClear := binary.BigEndian.Uint64(header[88:96])
		if features&externalData != 0 || autoClear&(1<<1) != 0 {
			return fmt.Errorf("qcow2 external data files are not allowed")
		}
		if features&corrupt != 0 || features&^uint64(0x1f) != 0 {
			return fmt.Errorf("qcow2 image is corrupt or uses unsupported features")
		}

		headerSize = int64(binary.BigEndian.Uint32(header[100:104]))
		if headerSize < v3HeaderSize || headerSize > clusterSize || headerSize%8 != 0 {
			return fmt.Errorf("invalid qcow2 header length")
		}
	}

	// Extensions also carry filenames. Scan only the bounded first cluster.
	extensions := make([]byte, clusterSize-headerSize)

	if _, err := file.ReadAt(extensions, headerSize); err != nil {
		return fmt.Errorf("truncated qcow2 header extensions")
	}

	for offset := int64(0); offset+8 <= int64(len(extensions)); {
		kind := binary.BigEndian.Uint32(extensions[offset : offset+4])
		length := int64(binary.BigEndian.Uint32(extensions[offset+4 : offset+8]))
		if kind == 0 {
			return nil
		}
		if kind == dataFileName {
			return fmt.Errorf("qcow2 external data files are not allowed")
		}

		offset += 8 + ((length + 7) &^ 7)
		if offset > int64(len(extensions)) {
			return fmt.Errorf("invalid qcow2 header extension length")
		}
	}

	return nil
}
