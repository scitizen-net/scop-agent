package main

import (
	"encoding/binary"
	"math"
)

// Gentle, low-volume two-note chime generated in memory (no shipped audio file).
// Smooth attacks/releases avoid clicks; the short notes do not mask game audio.
func criticalHealthChime() []byte {
	const sampleRate = 22050
	const duration = 0.40
	const n = int(sampleRate * duration)
	data := make([]byte, 44+n*2)
	copy(data[:4], "RIFF")
	binary.LittleEndian.PutUint32(data[4:], uint32(len(data)-8))
	copy(data[8:12], "WAVE")
	copy(data[12:16], "fmt ")
	binary.LittleEndian.PutUint32(data[16:], 16)
	binary.LittleEndian.PutUint16(data[20:], 1)
	binary.LittleEndian.PutUint16(data[22:], 1)
	binary.LittleEndian.PutUint32(data[24:], sampleRate)
	binary.LittleEndian.PutUint32(data[28:], sampleRate*2)
	binary.LittleEndian.PutUint16(data[32:], 2)
	binary.LittleEndian.PutUint16(data[34:], 16)
	copy(data[36:40], "data")
	binary.LittleEndian.PutUint32(data[40:], uint32(n*2))
	for i := 0; i < n; i++ {
		t := float64(i) / sampleRate
		var tone float64
		for note, start := range []float64{0.015, 0.210} {
			x := t - start
			if x < 0 || x >= 0.145 {
				continue
			}
			frequency := 660.0
			if note == 1 {
				frequency = 784.0
			}
			attack := math.Min(1, x/0.012)
			release := math.Min(1, (0.145-x)/0.038)
			envelope := math.Max(0, math.Min(attack, release))
			tone += 0.20 * envelope * (0.85*math.Sin(2*math.Pi*frequency*x) + 0.15*math.Sin(4*math.Pi*frequency*x))
		}
		binary.LittleEndian.PutUint16(data[44+2*i:], uint16(int16(tone*32767)))
	}
	return data
}
