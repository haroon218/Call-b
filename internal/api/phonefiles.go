package api

import (
	"cmp"
	"context"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// The setup files that desk phones read by themselves. Every maker has a format of its own.

type phoneKey struct {
	Kind  string `json:"kind"` // person park queue hours intercom page number voicemail pickup signin signout
	Value string `json:"value"`
	Label string `json:"label"`
}

// dial is what a key watches or dials. watch says that it has a lamp.
func (k phoneKey) dial() (number string, watch bool) {
	switch k.Kind {
	case "person", "park", "queue":
		return k.Value, true
	case "hours":
		return "*71" + k.Value, true
	case "intercom":
		return "*74" + k.Value, false
	case "page":
		return "*75" + k.Value, false
	case "voicemail":
		return "*97", false
	case "pickup":
		return "*8", false
	case "signin":
		return "*77", false
	case "signout":
		return "*76", false
	}
	return k.Value, false
}

var keyKinds = map[string]*regexp.Regexp{
	"person": regexp.MustCompile(`^[0-9]{2,6}$`), "park": regexp.MustCompile(`^7[0-9]{2}$`), "queue": regexp.MustCompile(`^[0-9]{2,6}$`), "hours": regexp.MustCompile(`^[0-9]{2}$`), "intercom": regexp.MustCompile(`^[0-9]{2,6}$`), "page": regexp.MustCompile(`^[0-9]{2,4}$`),
	"number": regexp.MustCompile(`^[+*#]?[0-9*#]{1,20}$`), "voicemail": regexp.MustCompile(`^$`), "pickup": regexp.MustCompile(`^$`), "signin": regexp.MustCompile(`^$`), "signout": regexp.MustCompile(`^$`),
}

// checkKeys reads and cleans the keys of a phone.
func checkKeys(h *hook) error {
	v, ok := h.Vals["keys"].(string)
	if !ok {
		return nil
	}
	var ks []phoneKey
	if json.Unmarshal([]byte(v), &ks) != nil || len(ks) > 60 {
		return badField("keys", "Use at most 60 keys.")
	}
	for i := range ks {
		k := &ks[i]
		k.Label, k.Value = cutRunes(strings.TrimSpace(k.Label), 24), strings.TrimSpace(k.Value)
		re := keyKinds[k.Kind]
		if re == nil {
			return badField("keys", fmt.Sprintf("Key %d: choose what it does.", i+1))
		}
		if re.String() == "^$" {
			k.Value = ""
		}
		if !re.MatchString(k.Value) {
			return badField("keys", fmt.Sprintf("Key %d: choose or enter where it leads.", i+1))
		}
	}
	b, _ := json.Marshal(ks)
	h.Vals["keys"] = string(b)
	return nil
}

// phoneFile is all that goes into a setup file.
type phoneFile struct {
	id, company             int64
	MAC, Brand, User, Pass  string
	Name, Label             string // on the display: the person or the place
	Server, Port, Transport string
	Admin, NTP, Base, Lang  string
	Zone                    *time.Location
	Keys                    []phoneKey
	Book                    bool
	endpoint, fetchedIP     string
	open                    bool
}

const phoneFileSQL = `SELECT d.id,d.company_id,d.mac,d.brand,d.name,d.shared,coalesce(d.endpoint_id,''),d.secret_enc,d.fetched_ip,d.open_until>now(),coalesce(x.name,''),coalesce(x.number,''),
	CASE WHEN jsonb_array_length(d.keys)>0 THEN d.keys ELSE coalesce(k.keys,'[]') END,k.id IS NOT NULL OR jsonb_array_length(d.keys)>0,c.timezone,s.token,s.server,s.transport,s.admin_pw_enc,s.ntp,s.book,s.lang
	FROM desk_phones d JOIN companies c ON c.id=d.company_id JOIN desk_setup s ON s.company_id=d.company_id LEFT JOIN extensions x ON x.id=d.extension_id LEFT JOIN phone_keysets k ON k.id=d.keyset_id WHERE d.enabled AND c.status IN ('active','trial') AND `

func (s *Server) phoneFile(ctx context.Context, where string, args ...any) (*phoneFile, error) {
	p := &phoneFile{}
	var name, sec, person, number, tz, token, admin string
	var shared, chosen bool
	if err := s.DB.Sys.QueryRow(ctx, phoneFileSQL+where, args...).Scan(&p.id, &p.company, &p.MAC, &p.Brand, &name, &shared, &p.endpoint, &sec, &p.fetchedIP, &p.open, &person, &number, &p.Keys, &chosen, &tz, &token, &p.Server, &p.Transport, &admin, &p.NTP, &p.Book, &p.Lang); err != nil {
		return nil, err
	}
	var err error
	if p.Pass, err = s.Box.Open(sec); err != nil {
		return nil, err
	}
	if p.Admin, err = s.Box.Open(admin); err != nil {
		return nil, err
	}
	p.User, p.Name, p.Label = p.endpoint, cmp.Or(person, name), strings.TrimSpace(number+" "+cmp.Or(person, name))
	p.Zone, _ = time.LoadLocation(tz)
	if p.Zone == nil {
		p.Zone = time.UTC
	}
	p.Server, p.Port = s.sipAddress(p.Server)
	p.Base = strings.TrimRight(s.Cfg.PublicURL, "/") + "/p/" + token + "/"
	if !chosen { // useful from the first minute
		if shared {
			p.Keys = append(p.Keys, phoneKey{"signin", "", "Sign in"}, phoneKey{"signout", "", "Sign out"})
		}
		p.Keys = append(p.Keys, phoneKey{"voicemail", "", "Messages"}, phoneKey{"park", "701", "Parked 1"}, phoneKey{"park", "702", "Parked 2"}, phoneKey{"pickup", "", "Pick up"})
	}
	s.nameKeys(ctx, p.company, p.Keys)
	return p, nil
}

// sipAddress is where phones sign in: what the company entered, or the address of the panel.
func (s *Server) sipAddress(own string) (host, port string) {
	_, port, _ = net.SplitHostPort(s.Cfg.SIPBind)
	host = cmp.Or(own, s.Cfg.SIPDomain)
	if h, p, err := net.SplitHostPort(host); err == nil {
		host, port = h, p
	}
	return host, cmp.Or(port, "5060")
}

// nameKeys fills in labels that nobody wrote.
func (s *Server) nameKeys(ctx context.Context, company int64, ks []phoneKey) {
	names := map[string]string{}
	if rows, err := s.DB.Sys.Query(ctx, `SELECT 'person',number,name FROM extensions WHERE company_id=$1 UNION ALL SELECT 'queue',number,name FROM queues WHERE company_id=$1 AND number<>'' UNION ALL SELECT 'hours',code,name FROM schedules WHERE company_id=$1 AND code<>'' UNION ALL SELECT 'page',number,name FROM page_groups WHERE company_id=$1 AND number<>''`, company); err == nil {
		for rows.Next() {
			var k, n, name string
			if rows.Scan(&k, &n, &name) == nil {
				names[k+n] = name
			}
		}
		rows.Close()
	}
	for i := range ks {
		k := &ks[i]
		if k.Label == "" {
			kind := k.Kind
			if kind == "intercom" {
				kind = "person"
			}
			k.Label = cmp.Or(names[kind+k.Value], map[string]string{"park": "Parked " + strings.TrimLeft(strings.TrimPrefix(k.Value, "7"), "0"), "voicemail": "Messages", "pickup": "Pick up", "signin": "Sign in", "signout": "Sign out"}[k.Kind], k.Value)
		}
		k.Label = cutRunes(k.Label, 20)
	}
}

func esc(s string) string {
	var b strings.Builder
	xml.EscapeText(&b, []byte(s))
	return b.String()
}

// line keeps a value on its line, so that a name cannot add settings of its own.
func line(s string) string {
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		if r < 32 {
			return ' '
		}
		return r
	}, s))
}

// offset is the difference to UTC today, with summer time. Phones read their file every day, so they follow the change.
func (p *phoneFile) offset() int { _, o := time.Now().In(p.Zone).Zone(); return o }

func hoursMinutes(sec int, sep string) string {
	sign := "+"
	if sec < 0 {
		sign, sec = "-", -sec
	}
	if m := sec / 60 % 60; m != 0 {
		return fmt.Sprintf("%s%d%s%02d", sign, sec/3600, sep, m)
	}
	return fmt.Sprintf("%s%d", sign, sec/3600)
}

// render writes the file for the maker of the phone.
func (p *phoneFile) render(name string) (body, kind string) {
	switch p.Brand {
	case "grandstream":
		return p.grandstream(), "application/xml"
	case "fanvil":
		return p.fanvil(), "application/xml"
	case "snom":
		return p.snom(), "application/xml"
	case "poly":
		if !strings.Contains(name, "setup") { // the first file names the others
			return `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` + "\n" + `<APPLICATION APP_FILE_PATH="" CONFIG_FILES="` + p.MAC + `-setup.cfg" MISC_FILES="" LOG_FILE_DIRECTORY="" OVERRIDES_DIRECTORY="" CONTACTS_DIRECTORY=""/>` + "\n", "application/xml"
		}
		return p.poly(), "application/xml"
	}
	return p.yealink(), "text/plain; charset=utf-8"
}

func (p *phoneFile) fileName() string {
	switch p.Brand {
	case "grandstream":
		return "cfg" + p.MAC + ".xml"
	case "snom":
		return p.MAC + ".xml"
	}
	return p.MAC + ".cfg"
}

func (p *phoneFile) yealink() string {
	var b strings.Builder
	w := func(k string, v any) { fmt.Fprintf(&b, "%s = %s\n", k, line(fmt.Sprint(v))) }
	b.WriteString("#!version:1.0.0.1\n")
	w("account.1.enable", 1)
	w("account.1.label", p.Label)
	w("account.1.display_name", p.Name)
	w("account.1.auth_name", p.User)
	w("account.1.user_name", p.User)
	w("account.1.password", p.Pass)
	w("account.1.sip_server.1.address", p.Server)
	w("account.1.sip_server.1.port", p.Port)
	w("account.1.sip_server.1.transport_type", map[bool]int{false: 0, true: 1}[p.Transport == "tcp"])
	w("account.1.sip_server.1.expires", 300)
	w("account.1.subscribe_mwi", 0) // it is told without asking
	w("account.1.alert_info_url_enable", 1)
	w("voice_mail.number.1", "*97")
	w("features.pickup.direct_pickup_enable", 1)
	w("features.pickup.direct_pickup_code", "*8")
	w("features.pickup.group_pickup_enable", 1)
	w("features.pickup.group_pickup_code", "*8")
	w("features.intercom.allow", 1)
	w("features.intercom.mute", 0)
	w("features.intercom.tone", 1)
	w("features.intercom.barge", 0)
	w("features.dnd.allow", 1)
	w("local_time.time_zone", hoursMinutes(p.offset(), ":"))
	w("local_time.time_zone_name", p.Zone.String())
	w("local_time.summer_time", 0)
	w("local_time.ntp_server1", p.NTP)
	if p.Admin != "" {
		w("static.security.user_password", "admin:"+p.Admin)
	}
	w("static.auto_provision.server.url", p.Base)
	w("static.auto_provision.repeat.enable", 1)
	w("static.auto_provision.repeat.minutes", 1440)
	if p.Book {
		w("remote_phonebook.data.1.name", "Company")
		w("remote_phonebook.data.1.url", p.Base+p.MAC+"-book.xml")
		w("features.remote_phonebook.enable", 1)
	}
	w("linekey.1.type", 15)
	w("linekey.1.line", 1)
	w("linekey.1.label", p.Label)
	for i := range 27 { // keys that are gone are cleared
		k := fmt.Sprintf("linekey.%d.", i+2)
		if i >= len(p.Keys) {
			w(k+"type", 0)
			continue
		}
		n, watch := p.Keys[i].dial()
		w(k+"type", map[bool]int{true: 16, false: 13}[watch])
		w(k+"line", 1)
		w(k+"value", n)
		w(k+"label", p.Keys[i].Label)
		if watch {
			w(k+"extension", "*8")
		}
	}
	return b.String()
}

func (p *phoneFile) grandstream() string {
	var b strings.Builder
	w := func(n int, v any) { fmt.Fprintf(&b, "  <P%d>%s</P%d>\n", n, esc(line(fmt.Sprint(v))), n) }
	b.WriteString("<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n<gs_provision version=\"1\">\n<mac>" + p.MAC + "</mac>\n<config version=\"1\">\n")
	w(271, 1)
	w(270, p.Label)
	w(47, p.Server+":"+p.Port)
	w(35, p.User)
	w(36, p.User)
	w(34, p.Pass)
	w(3, p.Name)
	w(33, "*97")
	w(31, 1)
	w(32, 5)
	w(99, 0)
	w(130, map[bool]int{false: 0, true: 1}[p.Transport == "tcp"])
	w(298, 1) // answers by itself when the call asks for it
	w(30, p.NTP)
	w(64, "customize")
	w(246, "UTC"+hoursMinutes(-p.offset(), ":")) // this format counts the other way round
	if p.Admin != "" {
		w(2, p.Admin)
	}
	secure := strings.HasPrefix(p.Base, "https")
	bare := strings.TrimSuffix(p.Base[strings.Index(p.Base, "://")+3:], "/")
	w(212, map[bool]int{false: 1, true: 2}[secure])
	w(237, bare)
	w(194, 1) // looks for a new file
	w(193, 1440)
	if p.Book {
		w(330, map[bool]int{false: 1, true: 3}[secure])
		w(331, bare+"/"+p.MAC)
		w(332, 720)
		w(333, 1)
	}
	// Line keys: the first is the line, the others have four settings each.
	w(1363, 0)
	w(1364, 0)
	for i, k := range p.Keys {
		if i > 4 { // the rest are the keys next to the display
			break
		}
		n, watch := k.dial()
		w(1365+2*i, map[bool]int{true: 1, false: 10}[watch])
		w(1366+2*i, 0)
		w(1467+2*i, k.Label)
		w(1468+2*i, n)
	}
	memory := [][4]int{{323, 301, 302, 303}, {324, 304, 305, 306}, {325, 307, 308, 309}, {326, 310, 311, 312}, {327, 313, 314, 315}, {328, 316, 317, 318}, {329, 319, 320, 321}}
	for i, at := range memory {
		if i+5 < len(p.Keys) {
			n, watch := p.Keys[i+5].dial()
			w(at[0], map[bool]int{true: 1, false: 0}[watch])
			w(at[1], 0)
			w(at[2], p.Keys[i+5].Label)
			w(at[3], n)
		}
	}
	b.WriteString("</config>\n</gs_provision>\n")
	return b.String()
}

func (p *phoneFile) fanvil() string {
	var b strings.Builder
	w := func(k string, v any) { fmt.Fprintf(&b, "<%s>%s</%s>\n", k, esc(line(fmt.Sprint(v))), k) }
	b.WriteString("<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n<VOIP_CONFIG_FILE>\n<version>2.0002</version>\n<GLOBAL_CONFIG_MODULE>\n")
	w("SNTP_Server", p.NTP)
	w("Enable_SNTP", 1)
	w("Time_Zone", p.offset()/900) // in quarters of an hour
	w("Enable_DST", 0)
	b.WriteString("</GLOBAL_CONFIG_MODULE>\n<TELE_CONFIG_MODULE>\n")
	w("Enable_Intercom", 1)
	w("Intercom_Mute", 0)
	w("Intercom_Tone", 1)
	w("Intercom_Barge", 0)
	b.WriteString("</TELE_CONFIG_MODULE>\n<SIP_CONFIG_MODULE>\n<SIP_Line_List>\n<SIP_Line_List_Entry>\n")
	w("ID", "SIP1")
	w("Phone_Number", p.User)
	w("Display_Name", p.Name)
	w("Sip_Name", p.Label)
	w("Register_Addr", p.Server)
	w("Register_Port", p.Port)
	w("Register_User", p.User)
	w("Register_Pswd", p.Pass)
	w("Register_TTL", 300)
	w("Enable_Reg", 1)
	w("Transport", map[bool]int{false: 0, true: 1}[p.Transport == "tcp"])
	w("MWI_Num", "*97")
	w("Pickup_Num", "*8")
	b.WriteString("</SIP_Line_List_Entry>\n</SIP_Line_List>\n</SIP_CONFIG_MODULE>\n")
	b.WriteString("<PHONE_CONFIG_MODULE>\n")
	if p.Book {
		b.WriteString("<Xml_PhoneBook>\n<Xml_PhoneBook_Entry>\n")
		w("ID", "XML-PBook1")
		w("Name", "Company")
		w("Addr", p.Base+p.MAC+"-book.xml")
		w("Policy", 0)
		w("Sipline", 0)
		b.WriteString("</Xml_PhoneBook_Entry>\n</Xml_PhoneBook>\n")
	}
	b.WriteString("<Function_Key>\n<Function_Key_Entry>\n<ID>Fkey1</ID>\n<Type>2</Type>\n<Value>SIP1</Value>\n<Title>" + esc(line(p.Label)) + "</Title>\n</Function_Key_Entry>\n")
	for i, k := range p.Keys {
		n, watch := k.dial()
		b.WriteString("<Function_Key_Entry>\n")
		w("ID", fmt.Sprintf("Fkey%d", i+2))
		w("Type", 1)
		w("Value", map[bool]string{true: n + "@1/ba*8" + n, false: n + "@1/f"}[watch])
		w("Title", k.Label)
		b.WriteString("</Function_Key_Entry>\n")
	}
	b.WriteString("</Function_Key>\n</PHONE_CONFIG_MODULE>\n")
	if p.Admin != "" {
		b.WriteString("<MMI_CONFIG_MODULE>\n<MMI_Account>\n<MMI_Account_Entry>\n")
		w("ID", "Account1")
		w("Name", "admin")
		w("Password", p.Admin)
		w("Level", 10)
		b.WriteString("</MMI_Account_Entry>\n</MMI_Account>\n</MMI_CONFIG_MODULE>\n")
	}
	b.WriteString("<AUTOUPDATE_CONFIG_MODULE>\n")
	w("Download_Server_IP", strings.TrimSuffix(p.Base, "/"))
	w("Config_File_Name", p.MAC+".cfg")
	w("Download_Protocol", map[bool]int{false: 4, true: 5}[strings.HasPrefix(p.Base, "https")])
	w("Download_Mode", 1)
	w("Download_Interval", 24)
	b.WriteString("</AUTOUPDATE_CONFIG_MODULE>\n</VOIP_CONFIG_FILE>\n")
	return b.String()
}

func (p *phoneFile) snom() string {
	var b strings.Builder
	w := func(k string, v any) { fmt.Fprintf(&b, "  <%s perm=\"RW\">%s</%s>\n", k, esc(line(fmt.Sprint(v))), k) }
	u := func(k string, v any) {
		fmt.Fprintf(&b, "  <%s idx=\"1\" perm=\"RW\">%s</%s>\n", k, esc(line(fmt.Sprint(v))), k)
	}
	b.WriteString("<?xml version=\"1.0\" encoding=\"utf-8\"?>\n<settings>\n <phone-settings e=\"2\">\n")
	host := p.Server + ":" + p.Port
	if p.Transport == "tcp" {
		host += ";transport=tcp"
	}
	u("user_active", "on")
	u("user_realname", p.Name)
	u("user_idle_text", p.Label)
	u("user_name", p.User)
	u("user_pname", p.User)
	u("user_pass", p.Pass)
	u("user_host", host)
	u("user_outbound", host)
	u("user_expiry", 300)
	u("user_mailbox", "*97")
	u("user_srtp", "off")
	w("answer_after_policy", "idle")
	w("intercom_enabled", "on")
	w("ntp_server", p.NTP)
	w("timezone", "")
	w("utc_offset", p.offset())
	w("setting_server", p.Base+"{mac}.xml")
	w("settings_refresh_timer", 86400)
	if p.Admin != "" {
		w("http_user", "admin")
		w("http_pass", p.Admin)
		w("admin_mode_password", p.Admin)
		w("admin_mode_password_confirm", p.Admin)
	}
	b.WriteString(" </phone-settings>\n <functionKeys e=\"2\">\n  <fkey idx=\"0\" context=\"1\" label=\"" + esc(line(p.Label)) + "\" perm=\"RW\">line</fkey>\n")
	for i, k := range p.Keys {
		n, watch := k.dial()
		v := "speed " + n
		if watch {
			v = "blf sip:" + n + "@" + p.Server + "|*8"
		}
		fmt.Fprintf(&b, "  <fkey idx=\"%d\" context=\"1\" label=\"%s\" perm=\"RW\">%s</fkey>\n", i+1, esc(k.Label), esc(v))
	}
	b.WriteString(" </functionKeys>\n")
	if p.Book {
		b.WriteString("@book@")
	}
	b.WriteString("</settings>\n")
	return b.String()
}

func (p *phoneFile) poly() string {
	var b strings.Builder
	w := func(k string, v any) { fmt.Fprintf(&b, "  %s=\"%s\"\n", k, esc(line(fmt.Sprint(v)))) }
	b.WriteString("<?xml version=\"1.0\" encoding=\"UTF-8\" standalone=\"yes\"?>\n<PHONE_CONFIG>\n <ALL\n")
	w("reg.1.displayName", p.Name)
	w("reg.1.label", p.Label)
	w("reg.1.address", p.User)
	w("reg.1.auth.userId", p.User)
	w("reg.1.auth.password", p.Pass)
	w("reg.1.server.1.address", p.Server)
	w("reg.1.server.1.port", p.Port)
	w("reg.1.server.1.transport", map[bool]string{false: "UDPOnly", true: "TCPOnly"}[p.Transport == "tcp"])
	w("reg.1.server.1.expires", 300)
	w("msg.bypassInstantMessage", 1)
	w("msg.mwi.1.callBackMode", "contact")
	w("msg.mwi.1.callBack", "*97")
	w("call.directedCallPickupMethod", "legacy")
	w("call.directedCallPickupString", "*8")
	w("voIpProt.SIP.alertInfo.1.class", "autoAnswer")
	w("voIpProt.SIP.alertInfo.1.value", "answer")
	w("tcpIpApp.sntp.address", p.NTP)
	w("tcpIpApp.sntp.address.overrideDHCP", 1)
	w("tcpIpApp.sntp.gmtOffset", p.offset())
	w("tcpIpApp.sntp.gmtOffset.overrideDHCP", 1)
	w("tcpIpApp.sntp.daylightSavings.enable", 0)
	w("prov.polling.enabled", 1)
	w("prov.polling.mode", "rel")
	w("prov.polling.period", 86400)
	w("feature.enhancedFeatureKeys.enabled", 1)
	w("device.set", 1)
	w("device.prov.serverName.set", 1) // the address may have changed
	w("device.prov.serverName", p.Base)
	if p.Admin != "" {
		w("device.auth.localAdminPassword.set", 1)
		w("device.auth.localAdminPassword", p.Admin)
	}
	at, soft := 0, 0
	for _, k := range p.Keys {
		n, watch := k.dial()
		if watch {
			at++
			r := fmt.Sprintf("attendant.resourceList.%d.", at)
			w(r+"address", n+"@"+p.Server)
			w(r+"label", k.Label)
			w(r+"type", map[bool]string{true: "automata", false: "normal"}[k.Kind != "person"])
		} else if soft < 10 {
			soft++
			r := fmt.Sprintf("softkey.%d.", soft)
			w(r+"label", k.Label)
			w(r+"action", n+"$Tinvite$")
			w(r+"enable", 1)
			w(r+"use.idle", 1)
		}
	}
	b.WriteString(" />\n</PHONE_CONFIG>\n")
	return b.String()
}

// book writes the colleagues and the phone book in the format of the phone.
func (s *Server) phoneBook(ctx context.Context, p *phoneFile) string {
	type entry struct{ name, number string }
	es := []entry{}
	if rows, err := s.DB.Sys.Query(ctx, "SELECT name,number FROM (SELECT 1 AS k,name,number FROM extensions WHERE company_id=$1 AND enabled UNION ALL SELECT 2,name,phone FROM phonebook WHERE company_id=$1) x ORDER BY k,lower(name) LIMIT 1000", p.company); err == nil {
		for rows.Next() {
			var e entry
			if rows.Scan(&e.name, &e.number) == nil {
				es = append(es, entry{esc(line(e.name)), esc(line(e.number))})
			}
		}
		rows.Close()
	}
	var b strings.Builder
	head, tail, one := "", "", ""
	switch p.Brand {
	case "grandstream":
		head, one, tail = "<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n<AddressBook>\n", "<Contact><FirstName>%s</FirstName><Phone type=\"Work\"><phonenumber>%s</phonenumber><accountindex>1</accountindex></Phone></Contact>\n", "</AddressBook>\n"
	case "poly":
		head, one, tail = "<?xml version=\"1.0\" encoding=\"UTF-8\" standalone=\"yes\"?>\n<directory><item_list>\n", "<item><fn>%s</fn><ct>%s</ct></item>\n", "</item_list></directory>\n"
	case "snom":
		head, one, tail = " <tbook e=\"2\" complete=\"true\">\n", "  <item context=\"active\" type=\"none\"><first_name>%s</first_name><number>%s</number></item>\n", " </tbook>\n"
	case "fanvil":
		head, one, tail = "<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n<PhoneDirectory>\n", "<DirectoryEntry><Name>%s</Name><Telephone>%s</Telephone></DirectoryEntry>\n", "</PhoneDirectory>\n"
	default:
		head, one, tail = "<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n<YealinkIPPhoneDirectory>\n", "<DirectoryEntry><Name>%s</Name><Telephone>%s</Telephone></DirectoryEntry>\n", "</YealinkIPPhoneDirectory>\n"
	}
	b.WriteString(head)
	for _, e := range es {
		fmt.Fprintf(&b, one, e.name, e.number)
	}
	b.WriteString(tail)
	return b.String()
}

var macRe = regexp.MustCompile(`(?i)([0-9a-f]{12})`)

// setupFile gives a phone its file. A new phone gets it for a day after it was added; later only the address that fetched it does.
func (s *Server) setupFile(w http.ResponseWriter, r *http.Request) error {
	ip := s.ip(r)
	if !s.limits.ok("setup:"+ip, 120, time.Minute) {
		return &Err{429, "slow_down", "Too many requests.", ""}
	}
	file := r.PathValue("file")
	m := macRe.FindString(file)
	if m == "" || strings.Trim(m, "0") == "" {
		return notFound()
	}
	p, err := s.phoneFile(r.Context(), "s.token=$1 AND d.mac=$2", r.PathValue("token"), strings.ToLower(m))
	if err != nil { // after a change of the address, phones we know get the new one from the old one
		if p, err = s.phoneFile(r.Context(), "s.old_token=$1 AND s.old_token<>'' AND s.old_until>now() AND d.mac=$2 AND d.fetched_ip=$3 AND $3<>''", r.PathValue("token"), strings.ToLower(m), ip); err == nil {
			p.open = true
		}
	}
	if err != nil || p.Brand == "other" {
		return notFound()
	}
	if !p.open && (ip != p.fetchedIP || ip == "") {
		s.DB.Sys.Exec(r.Context(), "UPDATE desk_phones SET refused_at=now(),refused_ip=$2 WHERE id=$1", p.id, ip)
		slog.Info("setup file refused", "phone", p.id)
		return &Err{403, "closed", "Allow this phone in the panel first.", ""}
	}
	var text, kind string
	if strings.Contains(file, "book") || strings.Contains(file, "directory") {
		text, kind = s.phoneBook(r.Context(), p), "application/xml"
	} else {
		text, kind = p.render(file)
		if p.Brand == "snom" && p.Book {
			text = strings.Replace(text, "@book@", s.phoneBook(r.Context(), p), 1)
		}
		s.DB.Sys.Exec(r.Context(), "UPDATE desk_phones SET fetched_at=now(),fetched_ip=$2,fetched_agent=$3,refused_at=NULL,refused_ip='',open_until=least(open_until,now()+interval '15 minutes') WHERE id=$1", p.id, ip, cutRunes(line(r.UserAgent()), 120))
	}
	w.Header().Set("Content-Type", kind)
	w.Header().Set("Cache-Control", "no-store")
	fmt.Fprint(w, text)
	return nil
}

// The first half of a hardware address belongs to the maker.
var makers = map[string]string{"805ec0": "yealink", "805e0c": "yealink", "249ad8": "yealink", "001565": "yealink", "44dbd2": "yealink", "c4fc22": "yealink", "c074ad": "grandstream", "000b82": "grandstream", "ec74d7": "grandstream", "0c383e": "fanvil", "000413": "snom", "64167f": "poly", "0004f2": "poly", "482567": "poly"}

// setupInfo is what someone needs who connects a phone by hand, or wants to look at the file.
func (s *Server) setupInfo(r *http.Request, id *Ident) (any, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	if _, err = s.deskSetupRow(r.Context(), id.Company); err != nil {
		return nil, err
	}
	p, err := s.phoneFile(r.Context(), "d.id=$1 AND d.company_id=$2", n, id.Company)
	if err != nil {
		return nil, notFound()
	}
	s.audit(r, id, "opened setup", "desk_phones", n, nil)
	out := M{"server": p.Server, "port": p.Port, "transport": p.Transport, "user": p.User, "password": p.Pass, "brand": p.Brand, "mac": p.MAC, "open": p.open}
	if p.Brand != "other" && p.MAC != "" {
		text, _ := p.render("setup")
		text = strings.Replace(text, "@book@", s.phoneBook(r.Context(), p), 1)
		hide := strings.NewReplacer(esc(line(p.Pass)), "••••••••")
		if p.Admin != "" {
			hide = strings.NewReplacer(esc(line(p.Pass)), "••••••••", esc(line(p.Admin)), "••••••••")
		}
		u := p.Base
		if p.Brand == "snom" {
			u += "{mac}.xml"
		}
		out["url"], out["file"], out["text"] = u, p.fileName(), hide.Replace(text)
		if h, err := url.Parse(p.Base); err == nil && (h.Hostname() == "localhost" || h.Hostname() == "127.0.0.1") {
			out["local"] = true // a phone cannot reach this address
		}
	}
	return out, nil
}
