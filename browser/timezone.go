package browser

import (
	"fmt"
	"time"
	_ "time/tzdata" // time zones work without the host's zoneinfo (Windows)

	"github.com/adrianliechti/scout/js"
)

// SetTimeZone makes the page see the IANA time zone name (Date, Intl), as
// CDP's Emulation.setTimezoneOverride does; "" restores Options.TimeZone.
func (p *Page) SetTimeZone(name string) error {
	var loc *time.Location
	if name != "" {
		l, err := loadZone(name)
		if err != nil {
			return err
		}
		loc = l
	}
	return p.Do(func(*Context) {
		p.timeZone = loc
		if p.rt != nil {
			p.rt.SetTimeZone(p.zone())
		}
	})
}

// TimeZone returns the identifier of the time zone the page sees.
func (p *Page) TimeZone() string {
	var name string
	_ = p.Do(func(*Context) { name = js.TimeZoneID(p.zone()) })
	return name
}

// zone is the page's time zone: the emulated one, else Options.TimeZone,
// else nil (the host's).
func (p *Page) zone() *time.Location {
	if p.timeZone != nil {
		return p.timeZone
	}
	if p.b.opts.TimeZone != "" {
		if l, err := loadZone(p.b.opts.TimeZone); err == nil {
			return l
		}
	}
	return nil
}

// loadZone loads an IANA zone or a UTC offset ("+05:30", as WebDriver
// BiDi allows); "UTC" and its aliases are UTC.
func loadZone(name string) (*time.Location, error) {
	if js.CanonicalTimeZone(name) == "UTC" {
		return time.UTC, nil
	}
	if len(name) == 6 && (name[0] == '+' || name[0] == '-') && name[3] == ':' {
		var h, m int
		if _, err := fmt.Sscanf(name[1:], "%2d:%2d", &h, &m); err == nil && h <= 23 && m <= 59 {
			off := (h*60 + m) * 60
			if name[0] == '-' {
				off = -off
			}
			return time.FixedZone(name, off), nil
		}
	}
	l, err := time.LoadLocation(name)
	if err != nil || name == "Local" {
		return nil, fmt.Errorf("invalid time zone %q", name)
	}
	return l, nil
}

// installTimeZoneNatives adds the helpers of the Intl polyfill:
// N.timeZone() names the page's zone, N.zonedFields(ms, zone) breaks a
// time value down in a zone ("" for the page's): [year, month (0-11),
// day, hours, minutes, seconds, weekday, offset in minutes, zone ID,
// daylight saving time, English zone name or ""], or null for an unknown
// zone.
func (c *Context) installTimeZoneNatives(n *js.Object) {
	vm := c.realm
	rt := c.page.jsRuntime()
	_ = n.Set("timeZone", newFn(vm, "timeZone", func(*js.Call) (js.Value, error) {
		return js.Str(rt.TimeZoneName()), nil
	}))
	_ = n.Set("zonedFields", newFn(vm, "zonedFields", func(call *js.Call) (js.Value, error) {
		ms := toNum(call.Arg(0))
		loc, id := rt.TimeZone(), rt.TimeZoneName()
		if z := call.Arg(1); !z.IsUndefined() && !z.IsNull() && toStr(z) != "" {
			l, err := loadZone(toStr(z))
			if err != nil {
				return js.Null, nil
			}
			loc, id = l, js.CanonicalTimeZone(l.String())
		}
		t := time.UnixMilli(int64(ms)).In(loc)
		_, off := t.Zone()
		vals := []js.Value{js.Int(int64(t.Year())), js.Int(int64(t.Month()) - 1), js.Int(int64(t.Day())), js.Int(int64(t.Hour())),
			js.Int(int64(t.Minute())), js.Int(int64(t.Second())), js.Int(int64(t.Weekday())), js.Int(int64(off / 60)), js.Str(id),
			js.Bool(t.IsDST()), js.Str(js.ZoneLongName(id, t.IsDST()))}
		return vm.NewArray(vals...).Value(), nil
	}))
}

// CheckTimeZone reports whether name is a time zone Options.TimeZone and
// SetTimeZone accept.
func CheckTimeZone(name string) error {
	if name == "" {
		return nil
	}
	_, err := loadZone(name)
	return err
}
