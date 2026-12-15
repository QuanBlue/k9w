package alerts

import "testing"

func TestCommandBotNamedAfterSpace(t *testing.T) {
	cases := []struct {
		text, bot, cmd, rest string
		ok                   bool
	}{
		{"/ask@vts_dms_global_bot how many", "vts_dms_global_bot", "/ask", "how many", true},
		{"/ask @vts_dms_global_bot how many", "vts_dms_global_bot", "/ask", "how many", true},
		{"/ask @VTS_DMS_GLOBAL_BOT, how many", "vts_dms_global_bot", "/ask", "how many", true},
		{"/ask @vts_dms_global_bot how many", "vts_dms_vn_bot", "", "", false},
		{"/ask@vts_dms_global_bot how many", "vts_dms_vn_bot", "", "", false},
		{"/ask how many", "vts_dms_vn_bot", "/ask", "how many", true},
		{"/ask @quannt39 what is wrong", "vts_dms_vn_bot", "/ask", "@quannt39 what is wrong", true},
		{"/ask @vts_dms_global_bot", "vts_dms_global_bot", "/ask", "", true},
		{"/ask: how many", "vts_dms_vn_bot", "/ask", "how many", true},
		{"/ask:how many", "vts_dms_vn_bot", "/ask", "how many", true},
		{"/ask@vts_dms_vn_bot: how many", "vts_dms_vn_bot", "/ask", "how many", true},
		{"/ask:", "vts_dms_vn_bot", "/ask", "", true},
	}
	for _, c := range cases {
		cmd, rest, ok := command(c.text, c.bot)
		if cmd != c.cmd || rest != c.rest || ok != c.ok {
			t.Errorf("command(%q, %q) = %q, %q, %v; want %q, %q, %v", c.text, c.bot, cmd, rest, ok, c.cmd, c.rest, c.ok)
		}
	}
}
