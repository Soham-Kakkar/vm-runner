// Package testutil holds fixtures shared by tests across packages.
package testutil

import "encoding/binary"

// QCOW2 returns a small standalone image equivalent to a 1 MiB qcow2 created
// with 512-byte clusters. It keeps upload tests independent of qemu-img.
func QCOW2() []byte {
	data := make([]byte, 1792)
	copy(data, "QFI\xfb")
	binary.BigEndian.PutUint32(data[4:], 3)
	binary.BigEndian.PutUint32(data[20:], 9)
	binary.BigEndian.PutUint64(data[24:], 1<<20)
	binary.BigEndian.PutUint32(data[36:], 32)
	binary.BigEndian.PutUint64(data[40:], 1536)
	binary.BigEndian.PutUint64(data[48:], 512)
	binary.BigEndian.PutUint32(data[56:], 1)
	binary.BigEndian.PutUint32(data[96:], 4)
	binary.BigEndian.PutUint32(data[100:], 112)
	binary.BigEndian.PutUint64(data[512:], 1024)
	for offset := 1024; offset < 1032; offset += 2 {
		binary.BigEndian.PutUint16(data[offset:], 1)
	}
	return data
}
