package dns

import (
	"encoding/binary"
	"net"
	"strings"
)

const (
	typeA     = 1
	classIN   = 1
	ttlSecs   = 5
	flagQR    = 0x8000
	flagAA    = 0x0400
	rcodeName = 3
)

func (r *Resolver) answer(query []byte) []byte {
	if len(query) < 12 {
		return nil
	}
	id := binary.BigEndian.Uint16(query[0:2])
	qdCount := binary.BigEndian.Uint16(query[4:6])
	if qdCount == 0 {
		return nil
	}

	name, qtype, qclass, end, ok := parseQuestion(query, 12)
	if !ok || qclass != classIN {
		return nil
	}

	ips := r.Lookup(name)
	if qtype != typeA {
		ips = nil
	}

	var ipv4 []net.IP
	for _, ip := range ips {
		if v4 := ip.To4(); v4 != nil {
			ipv4 = append(ipv4, v4)
		}
	}

	out := make([]byte, 0, 512)
	header := make([]byte, 12)
	binary.BigEndian.PutUint16(header[0:2], id)

	flags := uint16(flagQR | flagAA)
	if len(ipv4) == 0 {
		flags |= rcodeName
	}
	binary.BigEndian.PutUint16(header[2:4], flags)
	binary.BigEndian.PutUint16(header[4:6], 1)
	binary.BigEndian.PutUint16(header[6:8], uint16(len(ipv4)))
	out = append(out, header...)
	out = append(out, query[12:end]...)

	for _, ip := range ipv4 {
		out = appendName(out, name)
		rr := make([]byte, 10)
		binary.BigEndian.PutUint16(rr[0:2], typeA)
		binary.BigEndian.PutUint16(rr[2:4], classIN)
		binary.BigEndian.PutUint32(rr[4:8], ttlSecs)
		binary.BigEndian.PutUint16(rr[8:10], 4)
		out = append(out, rr...)
		out = append(out, ip...)
	}
	return out
}

func parseQuestion(msg []byte, off int) (name string, qtype, qclass uint16, end int, ok bool) {
	var parts []string
	for off < len(msg) {
		l := int(msg[off])
		off++
		if l == 0 {
			break
		}
		if l > 63 || off+l > len(msg) {
			return "", 0, 0, 0, false
		}
		parts = append(parts, string(msg[off:off+l]))
		off += l
	}
	if off+4 > len(msg) {
		return "", 0, 0, 0, false
	}
	qtype = binary.BigEndian.Uint16(msg[off : off+2])
	qclass = binary.BigEndian.Uint16(msg[off+2 : off+4])
	return strings.Join(parts, ".") + ".", qtype, qclass, off + 4, true
}

func appendName(out []byte, name string) []byte {
	for _, label := range strings.Split(strings.TrimSuffix(name, "."), ".") {
		out = append(out, byte(len(label)))
		out = append(out, label...)
	}
	return append(out, 0)
}

func buildQuery(id uint16, name string) []byte {
	out := make([]byte, 12)
	binary.BigEndian.PutUint16(out[0:2], id)
	binary.BigEndian.PutUint16(out[4:6], 1)
	out = appendName(out, ensureDot(name))
	tail := make([]byte, 4)
	binary.BigEndian.PutUint16(tail[0:2], typeA)
	binary.BigEndian.PutUint16(tail[2:4], classIN)
	return append(out, tail...)
}

func parseAnswers(msg []byte) []net.IP {
	if len(msg) < 12 {
		return nil
	}
	anCount := int(binary.BigEndian.Uint16(msg[6:8]))
	_, _, _, off, ok := parseQuestion(msg, 12)
	if !ok {
		return nil
	}

	var out []net.IP
	for i := 0; i < anCount && off < len(msg); i++ {
		for off < len(msg) {
			l := int(msg[off])
			if l == 0 {
				off++
				break
			}
			off += l + 1
		}
		if off+10 > len(msg) {
			break
		}
		rdLen := int(binary.BigEndian.Uint16(msg[off+8 : off+10]))
		off += 10
		if off+rdLen > len(msg) {
			break
		}
		if rdLen == 4 {
			out = append(out, net.IP(append([]byte{}, msg[off:off+4]...)))
		}
		off += rdLen
	}
	return out
}
