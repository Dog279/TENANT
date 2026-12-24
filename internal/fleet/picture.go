package fleet

import (
	"context"
	"fmt"
	"strings"
)

const maxPictures = 4

type Picture struct {
	Data []byte `json:"data"`
}

const (
	lostNotApproved = "nothing in this call was approved by the machine's master (a tool that only reads asks for nothing), and a picture leaves a machine only with a call that was approved"
	lostNotAsked    = "this machine's master did not ask for pictures, as a master on an older Tenant never does. Update Tenant on the master"
	lostTooMany     = "the tool made %d pictures and one answer carries at most %d"
	lostNotReady    = "the picture could not be made ready to send (%s)"
	lostNoFit       = "this Tenant has nothing to size a picture with"
	lostNotKept     = "a picture is sent only with a call's first answer, and the machine does not keep it. If you did not get it, look again"
	lostNoFrame     = "the picture does not fit in one frame of the link"
	lostOlderChild  = "the machine runs an older Tenant, whose link carries text only, so the picture stayed there. Update Tenant on that machine (tenant fleet update)"
	lostUnasked     = "the machine sent more pictures than this master asked for, so none was taken"

	olderChildKept = " picture(s) this tool made stayed on this machine: the link to its master carries text only"
)

func noPicture(why string) string {
	return "[fleet: NO PICTURE REACHED THE MODEL: " + why +
		". What the rest of this result says was done on the machine was done, but the picture was not seen: do not describe it or pick a position in it.]"
}

func pictureRoom(frame int) int { return frame / 8 * 3 }

func pictureBytes(pics []Picture) int {
	total := 0
	for _, p := range pics {
		total += len(p.Data)
	}
	return total
}

func keptByOlderChild(text string) bool {
	for range 2 {
		at := strings.LastIndexByte(text, '\n')
		if line := text[at+1:]; strings.HasPrefix(line, "[fleet: ") && strings.Contains(line, olderChildKept) {
			return true
		}
		text = text[:max(at, 0)]
	}
	return false
}

func OlderChildKept(res Result) Result {
	if res.Unsent || len(res.Pictures) > 0 || !keptByOlderChild(res.Text) {
		return res
	}
	text, clipped := cut(noPicture(lostOlderChild)+"\n"+res.Text, maxResultText)
	res.Text, res.Clipped, res.Unsent, res.IsError = text, res.Clipped || clipped, true, true
	return res
}

func pictureList(pics []Picture) string {
	each := make([]string, 0, len(pics))
	for _, p := range pics {
		each = append(each, fmt.Sprintf("%d bytes, sha256 %s", len(p.Data), sha256Hex(p.Data)))
	}
	return fmt.Sprintf("%d (%s)", len(pics), strings.Join(each, "; "))
}

func setPictures(ctx context.Context, sent []Picture, unsent bool) {
	if a, _ := ctx.Value(askKey{}).(*asker); a != nil {
		a.pictures, a.unsent = sent, unsent
	}
}

func (g *Gate) withPictures(ctx context.Context, c *gatedCall, text string) (string, string, string) {
	sent, why := g.carry(ctx, c)
	switch {
	case why != "":
		setPictures(ctx, nil, true)
		return noPicture(why) + "\n" + text, AuditError, "pictures not in the answer: " + why
	case len(sent) == 0:
		return text, AuditOK, ""
	}
	setPictures(ctx, sent, false)
	return text, AuditOK, "pictures in the answer: " + pictureList(sent)
}

func (g *Gate) carry(ctx context.Context, c *gatedCall) ([]Picture, string) {
	raw, made, allowed := c.pictures()
	a, _ := ctx.Value(askKey{}).(*asker)
	switch {
	case made == 0:
		return nil, ""
	case !allowed:
		return nil, lostNotApproved
	case a == nil || a.room <= 0:
		return nil, lostNotAsked
	case made > len(raw):
		return nil, fmt.Sprintf(lostTooMany, made, maxPictures)
	case g.Fit == nil:
		return nil, fmt.Sprintf(lostNotReady, lostNoFit)
	}
	g.fitting.Lock()
	defer g.fitting.Unlock()
	var sent []Picture
	total := 0
	for _, p := range raw {
		data, err := g.Fit(ctx, p, a.room-total)
		if err != nil {
			return nil, fmt.Sprintf(lostNotReady, clip(err.Error()))
		}
		if total += len(data); total > a.room {
			return nil, fmt.Sprintf(lostNotReady, "it is larger than the room that was left")
		}
		sent = append(sent, Picture{Data: data})
	}
	return sent, ""
}
