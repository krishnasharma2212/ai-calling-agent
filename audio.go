package main

import "encoding/binary"

// Phone audio is G.711 μ-law at 8 kHz. Gemini takes PCM16 at 16 kHz and sends
// back PCM16 at 24 kHz. These two functions convert in one pass with no buffering,
// which keeps the delay low.

var mulawDecode [256]int16 // μ-law byte → PCM16 sample
var mulawSegment [256]int8 // segment lookup for encoding

func init() {
	for i := range 256 {
		v := ^byte(i)
		sign := v >> 7
		exp := int16(v>>4) & 0x07
		man := int16(v) & 0x0F
		sample := (((man << 1) | 0x21) << exp) - 33
		sample <<= 2
		if sign != 0 {
			sample = -sample
		}
		mulawDecode[i] = sample
	}
	for i := range 256 {
		seg, v := int8(0), i
		for v > 1 && seg < 7 {
			v >>= 1
			seg++
		}
		mulawSegment[i] = seg
	}
}

func encodeMulaw(sample int16) byte {
	const bias, clip = 0x84, 32635
	sign := byte(0)
	s := int32(sample)
	if s < 0 {
		sign = 0x80
		s = -s
	}
	if s > clip {
		s = clip
	}
	s += bias
	seg := mulawSegment[(s>>7)&0xFF]
	man := (s >> (int32(seg) + 3)) & 0x0F
	return ^(sign | byte(seg)<<4 | byte(man))
}

// MulawToLinear16k decodes μ-law 8 kHz to PCM16-LE 16 kHz (linear interpolation).
func MulawToLinear16k(mulaw []byte) []byte {
	n := len(mulaw)
	if n == 0 {
		return nil
	}
	out := make([]byte, n*4)
	for i := 0; i < n-1; i++ {
		s0, s1 := mulawDecode[mulaw[i]], mulawDecode[mulaw[i+1]]
		binary.LittleEndian.PutUint16(out[i*4:], uint16(s0))
		binary.LittleEndian.PutUint16(out[i*4+2:], uint16(int16((int32(s0)+int32(s1))>>1)))
	}
	last := mulawDecode[mulaw[n-1]]
	binary.LittleEndian.PutUint16(out[(n-1)*4:], uint16(last))
	binary.LittleEndian.PutUint16(out[(n-1)*4+2:], uint16(last))
	return out
}

// LinearToMulaw converts PCM16-LE at inputRate to μ-law 8 kHz. Each output sample
// averages the input samples it replaces, a simple low-pass that keeps the voice clean.
func LinearToMulaw(pcm []byte, inputRate int) []byte {
	ratio := max(inputRate/8000, 1)
	nOut := len(pcm) / (ratio * 2)
	out := make([]byte, nOut)
	for i := range nOut {
		var sum int32
		for k := range ratio {
			sum += int32(int16(binary.LittleEndian.Uint16(pcm[(i*ratio+k)*2:])))
		}
		out[i] = encodeMulaw(int16(sum / int32(ratio)))
	}
	return out
}
