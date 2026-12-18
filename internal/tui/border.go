package tui

import (
	"math"
	"strings"
)

const (
	borderStride     = 112.0
	borderRestTravel = -3.0
)

// borderAnim holds the continuous composer border state so speed, direction
// and colour blend smoothly across turn status changes and resets.
type borderAnim struct {
	active     bool
	travel     float64
	speed      float64
	badgePhase float64
	badgeSpeed float64
	energy     float64
	idleMix    float64
	warnMix    float64
	softMix    float64
}

func borderTargets(status string, runningProcs int) (speed, badgeSpeed, energy, idleMix, warnMix, softMix float64) {
	switch status {
	case "thinking":
		return 1.50, 0.13, 1.0, 0, 0, 0
	case "running":
		return 1.35, 0.12, 1.0, 0, 0, 0
	case "streaming":
		return 1.15, 0.09, 0.95, 0, 0, 0
	case "loading", "compacting":
		return 0.95, 0.10, 0.85, 0, 0, 0
	case "waiting":
		return 0, 0, 0, 0, 1.0, 0
	}
	if runningProcs > 0 {
		return 0.40, 0.045, 0.65, 0, 0, 1.0
	}
	return 0, 0, 0, 1.0, 0, 0
}

// snap sets the border immediately to its target state, used on startup before
// the first animation tick runs.
func (b *borderAnim) snap(status string, runningProcs int) {
	speed, badgeSpeed, energy, idleMix, warnMix, softMix := borderTargets(status, runningProcs)
	b.active = true
	b.travel = borderRestTravel
	b.speed = speed
	b.badgePhase = 0
	b.badgeSpeed = badgeSpeed
	b.energy = energy
	b.idleMix = idleMix
	b.warnMix = warnMix
	b.softMix = softMix
}

// step advances the border by one 50ms animation frame and reports whether the
// border is still moving or blending toward its target state.
func (b *borderAnim) step(status string, runningProcs int) bool {
	if !b.active {
		b.snap(status, runningProcs)
		return b.energy > 0
	}
	tSpeed, tBadgeSpeed, tEnergy, tIdle, tWarn, tSoft := borderTargets(status, runningProcs)

	if b.energy == 0 && b.speed == 0 && tSpeed > 0 {
		b.speed = tSpeed * 0.5
	}

	speedFactor := 0.16
	if tSpeed == 0 && b.energy > 0.05 {
		speedFactor = 0.06
	}
	energyFactor := 0.16
	if tEnergy > b.energy {
		energyFactor = 0.20
	}

	var c1, c2, c3, c4, c5, c6 bool
	b.speed, c1 = approach(b.speed, tSpeed, speedFactor)
	b.badgeSpeed, c2 = approach(b.badgeSpeed, tBadgeSpeed, 0.18)
	b.energy, c3 = approach(b.energy, tEnergy, energyFactor)
	b.idleMix, c4 = approach(b.idleMix, tIdle, 0.22)
	b.warnMix, c5 = approach(b.warnMix, tWarn, 0.22)
	b.softMix, c6 = approach(b.softMix, tSoft, 0.20)

	if b.speed > 0 {
		b.travel += b.speed
		if b.travel >= borderStride {
			b.travel = math.Mod(b.travel, borderStride)
		}
	}
	if b.badgeSpeed > 0 {
		b.badgePhase += b.badgeSpeed
		if b.badgePhase >= 2*math.Pi {
			b.badgePhase = math.Mod(b.badgePhase, 2*math.Pi)
		}
	}

	if tEnergy == 0 && b.energy == 0 && !c4 && !c5 && !c6 {
		b.speed = 0
		b.badgeSpeed = 0
		b.travel = borderRestTravel
		b.badgePhase = 0
		return false
	}
	return c1 || c2 || c3 || c4 || c5 || c6 || b.energy > 0 || b.speed > 0 || b.badgeSpeed > 0
}

func approach(cur, target, factor float64) (float64, bool) {
	diff := target - cur
	if math.Abs(diff) <= 0.008 {
		if cur == target {
			return target, false
		}
		return target, true
	}
	return cur + diff*factor, true
}

// borderStateFor returns the live smoothed border state when present, or a
// deterministic snapshot derived from phase for stateless callers and tests.
func borderStateFor(m Model, phase int) borderAnim {
	if m.Border.active {
		return m.Border
	}
	var b borderAnim
	b.snap(m.Status, m.RunningProcs)
	if b.speed > 0 {
		b.travel = math.Mod(float64(phase)*b.speed*2.0, borderStride)
	}
	if b.badgeSpeed > 0 {
		b.badgePhase = math.Mod(float64(phase)*b.badgeSpeed*2.0, 2*math.Pi)
	}
	return b
}

func wrapSigned(d, period float64) float64 {
	d = math.Mod(d, period)
	if d > period/2 {
		d -= period
	} else if d < -period/2 {
		d += period
	}
	return d
}

// pulseEnvelope evaluates a single directional comet travelling toward larger
// coordinates (left to right): crisp leading edge, bright core, smooth tail.
func pulseEnvelope(coord, travel float64) float64 {
	delta := wrapSigned(coord-travel, borderStride)
	if math.Abs(delta) <= 0.6 {
		return 1.0
	}
	var e float64
	if delta > 0 {
		d := delta - 0.6
		e = math.Exp(-(d * d) / (2 * 2.0 * 2.0))
	} else {
		d := -delta - 0.6
		e = math.Exp(-(d * d) / (2 * 5.5 * 5.5))
	}
	if e < 0.02 {
		return 0
	}
	return e
}

func activePulseRGB(e float64, th Theme) rgb {
	switch {
	case e <= 0:
		return th.mutedRGB
	case e < 0.25:
		return lerpRGB(th.mutedRGB, th.tealRGB, e/0.25)
	case e < 0.55:
		return lerpRGB(th.tealRGB, th.edgeRGB, (e-0.25)/0.30)
	case e < 0.80:
		return lerpRGB(th.edgeRGB, th.vividRGB, (e-0.55)/0.25)
	default:
		return lerpRGB(th.vividRGB, th.okRGB, (e-0.80)/0.20)
	}
}

func softPulseRGB(e float64, th Theme) rgb {
	switch {
	case e <= 0:
		return th.mutedRGB
	case e < 0.50:
		return lerpRGB(th.mutedRGB, th.tealRGB, e/0.50)
	default:
		return lerpRGB(th.tealRGB, th.midRGB, (e-0.50)/0.50)
	}
}

func threeStopRGB(a, mid, c rgb, t float64) rgb {
	if t <= 0.5 {
		return lerpRGB(a, mid, t*2)
	}
	return lerpRGB(mid, c, (t-0.5)*2)
}

func borderDashColor(st borderAnim, coord float64, th Theme) string {
	if !th.hasRGB {
		if st.warnMix >= 0.5 {
			return th.Warn
		}
		if st.idleMix >= 0.5 {
			return th.Teal
		}
		return th.Muted
	}
	col := th.mutedRGB
	if st.energy > 0 {
		if e := pulseEnvelope(coord, st.travel); e > 0 {
			stateCol := lerpRGB(activePulseRGB(e, th), softPulseRGB(e, th), st.softMix)
			col = lerpRGB(th.mutedRGB, stateCol, st.energy)
		}
	}
	col = lerpRGB(col, th.tealRGB, st.idleMix)
	col = lerpRGB(col, th.warnRGB, st.warnMix)
	return col.fg()
}

func borderBadgeColor(st borderAnim, th Theme) string {
	if !th.hasRGB {
		if st.warnMix >= 0.5 {
			return th.Warn
		}
		if st.idleMix >= 0.5 {
			return th.Teal
		}
		return th.Mid
	}
	b := 0.5 - 0.5*math.Cos(st.badgePhase)
	activeCol := threeStopRGB(th.mutedRGB, th.midRGB, th.vividRGB, b)
	softCol := threeStopRGB(th.mutedRGB, th.tealRGB, th.midRGB, b)
	col := lerpRGB(activeCol, softCol, st.softMix)
	col = lerpRGB(col, th.tealRGB, st.idleMix)
	col = lerpRGB(col, th.warnRGB, st.warnMix)
	return col.fg()
}

// renderDashedLine draws a horizontal dashed border using "╴" segments with a
// smooth left-to-right travelling highlight.
func renderDashedLine(st borderAnim, startCoord float64, width int, th Theme) string {
	if width <= 0 {
		return ""
	}
	if st.energy <= 0 {
		return borderDashColor(st, startCoord, th) + strings.Repeat("╴", width)
	}
	var b strings.Builder
	b.Grow(width * 8)
	lastCol := ""
	for i := 0; i < width; i++ {
		col := borderDashColor(st, startCoord+float64(i), th)
		if col != lastCol {
			b.WriteString(col)
			lastCol = col
		}
		b.WriteString("╴")
	}
	return b.String()
}
