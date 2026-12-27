package tools

// ansiStripper removes terminal CSI/OSC escape sequences and carriage returns
// from PTY output so marker detection and model-visible text never see raw
// terminal control codes. Handles escape sequences split across reads.
type ansiStripper struct {
	pending   []byte
	pendingCR bool
}

func (s *ansiStripper) feed(p []byte, flush bool) []byte {
	in := append(s.pending, p...)
	s.pending = s.pending[:0]
	if s.pendingCR {
		in = append([]byte{'\r'}, in...)
		s.pendingCR = false
	}
	out := make([]byte, 0, len(in))
	i := 0
	for i < len(in) {
		c := in[i]
		if c == 0x07 { // BEL (unattached) is removed
			i++
			continue
		}
		if c == '\r' {
			// Defer a trailing CR in case the next chunk starts with LF.
			if i == len(in)-1 && !flush {
				s.pendingCR = true
				i++
				continue
			}
			// If next byte is LF, skip CR and emit LF once.
			if i+1 < len(in) && in[i+1] == '\n' {
				out = append(out, '\n')
				i += 2
				continue
			}
			out = append(out, '\n')
			i++
			continue
		}
		if c == 0x1b { // ESC
			if i+1 >= len(in) {
				if !flush {
					s.pending = append(s.pending, in[i:]...)
					break
				}
				break
			}
			next := in[i+1]
			if next == '[' { // CSI: ESC [ params final(0x40..0x7e)
				j := i + 2
				for j < len(in) {
					b := in[j]
					if b >= 0x40 && b <= 0x7e {
						break
					}
					j++
				}
				if j >= len(in) {
					if !flush {
						s.pending = append(s.pending, in[i:]...)
						return out
					}
					break
				}
				i = j + 1
				continue
			}
			if next == ']' { // OSC: ESC ] ... BEL or ESC \
				j := i + 2
				terminated := false
				for j < len(in) {
					if in[j] == 0x07 {
						j++
						terminated = true
						break
					}
					if in[j] == 0x1b && j+1 < len(in) && in[j+1] == '\\' {
						j += 2
						terminated = true
						break
					}
					j++
				}
				if !terminated {
					if !flush {
						s.pending = append(s.pending, in[i:]...)
						return out
					}
					break
				}
				i = j
				continue
			}
			// Other 2-byte escape sequences.
			i += 2
			continue
		}
		out = append(out, c)
		i++
	}
	return out
}
