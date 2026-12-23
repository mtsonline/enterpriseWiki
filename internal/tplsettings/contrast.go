package tplsettings

import (
	"fmt"
	"math"
	"strconv"
)

// Contrast of colour settings (decision of the project owner of
// 22.12.2026): a colour shown on another one (ContrastOn) needs WCAG AA
// for text, 4.5:1, in templates of code just as in templates of data.
// Saving refuses a pair below and names the nearest colour that passes.

// MinTextContrast is the contrast a colour needs on the colours it is
// shown on (WCAG 2.2, 1.4.3).
const MinTextContrast = 4.5

// Contrast is the contrast ratio of two colours #rrggbb (WCAG 2.2); 1
// when one of them is not such a colour.
func Contrast(a, b string) float64 {
	if !colorRe.MatchString(a) || !colorRe.MatchString(b) {
		return 1
	}
	la, lb := Luminance(a), Luminance(b)
	if la < lb {
		la, lb = lb, la
	}
	return (la + 0.05) / (lb + 0.05)
}

func channels(hex string) [3]float64 {
	x, _ := strconv.ParseUint(hex[1:], 16, 32)
	return [3]float64{float64(x >> 16 & 0xff), float64(x >> 8 & 0xff), float64(x & 0xff)}
}

// Luminance is the relative luminance of a colour #rrggbb (WCAG 2.2); 0
// for anything else.
func Luminance(hex string) float64 {
	if !colorRe.MatchString(hex) {
		return 0
	}
	c := channels(hex)
	lin := func(v float64) float64 {
		v /= 255
		if v <= 0.04045 {
			return v / 12.92
		}
		return math.Pow((v+0.055)/1.055, 2.4)
	}
	return 0.2126*lin(c[0]) + 0.7152*lin(c[1]) + 0.0722*lin(c[2])
}

// Suggest is the nearest colour to fore (the same hue, mixed toward black
// or white in steps of 1 %) with at least min contrast on back; "" when
// even black and white do not reach it. The designer of templates of data
// suggests the same (contrast.ts).
func Suggest(fore, back string, min float64) string {
	if !colorRe.MatchString(fore) || !colorRe.MatchString(back) {
		return ""
	}
	if Contrast(fore, back) >= min {
		return fore
	}
	f := channels(fore)
	best, bestStep := "", 101
	for _, target := range []float64{0, 255} {
		for step := 1; step <= 100 && step < bestStep; step++ {
			k := float64(step) / 100
			c := fmt.Sprintf("#%02x%02x%02x", mix(f[0], target, k), mix(f[1], target, k), mix(f[2], target, k))
			if Contrast(c, back) >= min {
				best, bestStep = c, step
				break
			}
		}
	}
	return best
}

func mix(v, target, k float64) int {
	return int(math.Round(math.Max(0, math.Min(255, v+(target-v)*k))))
}

// ContrastProblem is a colour with too little contrast on another one.
type ContrastProblem struct {
	Key        string  // the colour setting
	On         string  // the colour it is shown on (a key or #rrggbb)
	Ratio      float64 // the contrast now
	Suggestion string  // the nearest colour that passes ("" if none)
}

// ContrastProblems checks every colour setting against the colours it is
// shown on, with the effective values (Effective). Only pairs with a
// changed value (a key in changed) are checked: the defaults of a template
// are checked when it is built (a unit test for the templates of the core).
func ContrastProblems(list []Setting, effective map[string]any, changed map[string]any) []ContrastProblem {
	color := func(k string) (string, bool) {
		if colorRe.MatchString(k) {
			return k, true
		}
		v, ok := effective[k].(string)
		return v, ok && colorRe.MatchString(v)
	}
	var out []ContrastProblem
	for _, s := range list {
		if s.Kind != KindColor {
			continue
		}
		fore, ok := color(s.Key)
		if !ok {
			continue
		}
		for _, on := range s.ContrastOn {
			_, foreChanged := changed[s.Key]
			_, backChanged := changed[on]
			if !foreChanged && !backChanged {
				continue
			}
			back, ok := color(on)
			if !ok {
				continue
			}
			if r := Contrast(fore, back); r < MinTextContrast {
				out = append(out, ContrastProblem{Key: s.Key, On: on, Ratio: r, Suggestion: Suggest(fore, back, MinTextContrast)})
			}
		}
	}
	return out
}
