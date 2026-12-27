package splash

import "math"

// AAGammaExp is splashAAGamma (Splash.cc:66): the gamma exponent used
// to build the antialias coverage LUT.
const AAGammaExp = 1.5

// aaSize is splashAASize (SplashTypes.h:46): the sub-pixel scale factor.
const aaSize = 4

// aaGammaLen is splashAASize*splashAASize+1 = 17 (Splash.h:325).
const aaGammaLen = aaSize*aaSize + 1

// Floor returns int(floor(x)) using the portable branch of splashFloor (SplashMath.h:80-86).
func Floor(x float64) int {
	if x > 0 {
		return int(x)
	}
	return int(math.Floor(x))
}

// Ceil returns int(ceil(x)) per splashCeil (SplashMath.h:130).
func Ceil(x float64) int {
	return int(math.Ceil(x))
}

// Round returns Floor(x+0.5) per splashRound (SplashMath.h:175); NOT banker's rounding.
func Round(x float64) int {
	return Floor(x + 0.5)
}

// Avg returns 0.5*(x+y) per splashAvg (SplashMath.h:179-182).
func Avg(x, y float64) float64 {
	return 0.5 * (x + y)
}

// Div255 maps [0,255*255] -> [0,255] via (x+(x>>8)+0x80)>>8 (Splash.cc:74-77).
func Div255(x int) int {
	return (x + (x >> 8) + 0x80) >> 8
}

// div255Trunc computes exact truncating x / 255 for all x in [0, 65025]
// without an integer division instruction.
func div255Trunc(x int) byte {
	return byte((x + 1 + (x >> 8)) >> 8)
}

// recip24Table stores ceiling 24-bit fixed-point reciprocals ceil(2^24 / d)
// for d in [1..255]. For all d in [1..255] and num in [0..255*d] (<= 65025),
// worst-case error num*(d-1) <= 65025*254 = 16,516,350 < 2^24 = 16,777,216,
// guaranteeing (uint64(num) * uint64(recip24Table[d])) >> 24 == num / d bit-for-bit.
var recip24Table = func() [256]uint32 {
	var t [256]uint32
	for d := 1; d < 256; d++ {
		t[d] = uint32(((1 << 24) + d - 1) / d)
	}
	return t
}()

func divByAlpha255(num, alpha int) byte {
	return byte((uint64(num) * uint64(recip24Table[alpha])) >> 24)
}

// AAGamma returns the 17-entry LUT aaGamma[i] = round(pow(i/16, 1.5)*255) (Splash.cc:1455-1457).
func AAGamma() [aaGammaLen]uint8 {
	var lut [aaGammaLen]uint8
	for i := 0; i < aaGammaLen; i++ {
		lut[i] = uint8(Round(math.Pow(float64(i)/float64(aaGammaLen-1), AAGammaExp) * 255))
	}
	return lut
}
