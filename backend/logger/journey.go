package logger

import "context"

// Journey tags log entries with the vehicle visit they belong to, so the
// journey page can list a plate's visits step by step. BTID is empty until
// the entry is opened. Party is who a request went to: a vendor config name,
// or "S&B".
type Journey struct {
	BTID  string
	LPN   string
	Party string
}

type journeyKey struct{}

func WithJourney(ctx context.Context, j Journey) context.Context {
	return context.WithValue(ctx, journeyKey{}, j)
}

// JourneyFrom returns the journey on ctx; ok is false when there is none or it
// has no plate to list it under.
func JourneyFrom(ctx context.Context) (Journey, bool) {
	j, _ := ctx.Value(journeyKey{}).(Journey)
	return j, j.LPN != ""
}

// Ctx is a background context carrying j, for outgoing requests.
func (j Journey) Ctx() context.Context {
	return WithJourney(context.Background(), j)
}

// Tag adds the journey keys to fields and returns it. Without a plate there
// is nothing to list the entry under, so fields are returned as they are.
func (j Journey) Tag(step string, fields map[string]any) map[string]any {
	if fields == nil {
		fields = map[string]any{}
	}
	if j.LPN == "" {
		return fields
	}
	fields["step"] = step
	fields["btid"] = j.BTID
	fields["lpn"] = j.LPN
	if j.Party != "" {
		fields["party"] = j.Party
	}
	return fields
}

// Step logs one stage of the visit; message is the step name.
func (j Journey) Step(level, step string, fields map[string]any) {
	LogData(level, step, j.Tag(step, fields))
}
