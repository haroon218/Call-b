package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/haroon218/call-b/internal/db"
	"github.com/haroon218/call-b/internal/flow"
)

// Channels beside Facebook and Instagram: pages on LinkedIn, TikTok, YouTube, and places on Google Maps.
// Posts for them stand in the same calendar. The reviews of places on Google come to the other reviews.

const postEdit = "meta.edit|outreach.edit"

type netChannel struct {
	ID, Company        int64
	Kind, Remote, Name string
	Login              *int64
}

var channelNames = map[string]string{"facebook": "Facebook", "instagram": "Instagram", "linkedin": "LinkedIn", "tiktok": "TikTok", "youtube": "YouTube", "business": "Google Business"}

// The sign-in that each kind of channel needs: the app, and what it is for.
var channelLogin = map[string][2]string{"linkedin": {"linkedin_pages", "pages"}, "tiktok": {"tiktok", "posts"}, "youtube": {"google", "youtube"}, "business": {"google", "business"}}

func channelResources() {
	define(&Resource{Name: "net_channels", Module: mktMod, Label: "Channels", One: "channel", Table: "net_channels", View: netSee + "|meta.edit", Edit: postEdit, NoCreate: true, Search: []string{"name"}, Order: "t.kind,t.name", Empty: "LinkedIn pages, TikTok, YouTube and Google Business show up here once somebody signs in.",
		Extra:  "t.image,t.problem,t.looked_at,(SELECT l.name FROM net_logins l WHERE l.id=t.login_id) AS login,(SELECT l.problem FROM net_logins l WHERE l.id=t.login_id) AS login_problem,(SELECT count(*) FROM post_targets p WHERE p.channel_id=t.id AND p.state='done') AS posts,(SELECT count(*) FROM reviews r WHERE r.channel_id=t.id) AS reviews",
		Fields: []Field{f("kind", "Network", "enum").E("linkedin", "tiktok", "youtube", "business").RO().L(), f("name", "Name", "text").RO().L(), f("enabled", "On", "bool").D(true).L(), f("created_at", "Created", "ts").RO()}})
}

func (s *Server) channelRoutes() {
	h := s.handle
	h("GET /api/net/channels/ready", postEdit, func(r *http.Request, id *Ident) (any, error) {
		out := M{}
		rows, err := s.DB.Sys.Query(r.Context(), "SELECT provider FROM net_apps WHERE company_id=$1 OR company_id IS NULL", id.Company)
		if err != nil {
			return nil, err
		}
		l, err := pgx.CollectRows(rows, pgx.RowTo[string])
		for k, x := range channelLogin {
			out[k] = M{"app": x[0], "goal": x[1], "ready": slices.Contains(l, x[0])}
		}
		return out, err
	})
	// What the network lets us choose for a post. TikTok wants to be asked each time.
	h("GET /api/net/channels/{id}/options", postEdit, func(r *http.Request, id *Ident) (any, error) {
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		c, err := s.channel(r.Context(), id.Company, n)
		if err != nil {
			return nil, notFound()
		}
		if c.Kind != "tiktok" {
			return M{}, nil
		}
		tok, err := s.channelToken(r.Context(), c)
		if err != nil {
			return nil, netSay(err)
		}
		x, err := s.tiktokCreator(r.Context(), tok)
		if err != nil {
			return nil, netSay(err)
		}
		return M{"name": flow.Pick(x, "creator_nickname"), "who": x["privacy_level_options"], "comments": x["comment_disabled"] != true, "duet": x["duet_disabled"] != true, "stitch": x["stitch_disabled"] != true, "seconds": x["max_video_post_duration_sec"]}, nil
	})
}

func (s *Server) channel(ctx context.Context, company, id int64) (*netChannel, error) {
	var c netChannel
	return &c, s.DB.Sys.QueryRow(ctx, "SELECT id,company_id,kind,remote,name,login_id FROM net_channels WHERE id=$1 AND company_id=$2 AND enabled", id, company).Scan(&c.ID, &c.Company, &c.Kind, &c.Remote, &c.Name, &c.Login)
}

func (s *Server) channelToken(ctx context.Context, c *netChannel) (string, error) {
	if c.Login == nil {
		return "", errSignIn
	}
	return s.netToken(ctx, *c.Login)
}

// ── after a sign-in ──

type found struct{ Remote, Name, Image string }

// netFind lists what a person may post to.
func (s *Server) netFind(ctx context.Context, kind, tok string) ([]found, error) {
	l := []found{}
	list := func(x any, k string) []any {
		m, _ := x.(map[string]any)
		a, _ := m[k].([]any)
		return a
	}
	switch kind {
	case "linkedin":
		w := s.linkedin(tok)
		x, err := w.do(ctx, "GET", "/rest/organizationAcls?q=roleAssignee&role=ADMINISTRATOR&state=APPROVED&count=100", nil)
		if err != nil {
			return nil, err
		}
		ids := []string{}
		for _, e := range list(x, "elements") {
			u := first(flow.Pick(e, "organization"), flow.Pick(e, "organizationTarget"))
			if n := strings.TrimPrefix(u, "urn:li:organization:"); netDigits.MatchString(n) && !slices.Contains(ids, n) {
				ids = append(ids, n)
			}
		}
		if len(ids) == 0 {
			return l, nil
		}
		if x, err = w.do(ctx, "GET", "/rest/organizations?ids=List("+strings.Join(ids, ",")+")", nil); err != nil {
			return nil, err
		}
		for _, n := range ids {
			l = append(l, found{Remote: n, Name: first(flow.Pick(x, "results."+n+".localizedName"), "Page "+n)})
		}
	case "tiktok":
		x, err := s.tiktok(ctx, tok, "GET", "/v2/user/info/?fields=open_id,display_name,avatar_url", nil)
		if err != nil {
			return nil, err
		}
		if n := flow.Pick(x, "user.open_id"); n != "" {
			l = append(l, found{n, first(flow.Pick(x, "user.display_name"), "TikTok"), flow.Pick(x, "user.avatar_url")})
		}
	case "youtube":
		x, err := s.netWeb("YouTube", "gapi", tok).do(ctx, "GET", "/youtube/v3/channels?part=snippet&mine=true", nil)
		if err != nil {
			return nil, err
		}
		for _, e := range list(x, "items") {
			l = append(l, found{flow.Pick(e, "id"), flow.Pick(e, "snippet.title"), flow.Pick(e, "snippet.thumbnails.default.url")})
		}
	case "business":
		acc, err := s.netWeb("Google", "gbacc", tok).do(ctx, "GET", "/v1/accounts?pageSize=20", nil)
		if err != nil {
			return nil, err
		}
		w := s.netWeb("Google", "gbinfo", tok)
		for _, a := range list(acc, "accounts") {
			for page, n := "", 0; n < 10; n++ {
				x, err := w.do(ctx, "GET", "/v1/"+flow.Pick(a, "name")+"/locations?readMask=name,title,storefrontAddress&pageSize=100&pageToken="+url.QueryEscape(page), nil)
				if err != nil {
					return nil, err
				}
				for _, e := range list(x, "locations") {
					name := flow.Pick(e, "title")
					if t := flow.Pick(e, "storefrontAddress.locality"); t != "" {
						name += ", " + t
					}
					l = append(l, found{Remote: flow.Pick(a, "name") + "/" + flow.Pick(e, "name"), Name: name})
				}
				if page = flow.Pick(x, "nextPageToken"); page == "" {
					break
				}
			}
		}
	}
	return l, nil
}

// channelsCame keeps the channels of a new sign-in. With more than five, a person chooses which ones to use.
func (s *Server) channelsCame(ctx context.Context, tx pgx.Tx, company, login int64, kind string, l []found) error {
	for _, x := range l {
		if x.Remote == "" {
			continue
		}
		if _, err := tx.Exec(ctx, "INSERT INTO net_channels(company_id,login_id,kind,remote,name,image,enabled) VALUES($1,$2,$3,$4,$5,$6,$7) ON CONFLICT (company_id,kind,remote) DO UPDATE SET login_id=excluded.login_id,name=excluded.name,image=excluded.image,problem='',looked_at=NULL",
			company, login, kind, x.Remote, cutRunes(x.Name, 200), x.Image, len(l) <= 5); err != nil {
			return err
		}
	}
	return nil
}

// ── what fits ──

type netOptions struct {
	Title    string `json:"title,omitempty"`
	Who      string `json:"who,omitempty"` // who can see it
	Comments bool   `json:"comments,omitempty"`
	Duet     bool   `json:"duet,omitempty"`
	Stitch   bool   `json:"stitch,omitempty"`
	Own      bool   `json:"own,omitempty"`     // promotes our own business
	Partner  bool   `json:"partner,omitempty"` // promotes somebody else for money
	Kids     bool   `json:"kids,omitempty"`
	Button   string `json:"button,omitempty"`
}

var tiktokWho = []string{"PUBLIC_TO_EVERYONE", "MUTUAL_FOLLOW_FRIENDS", "FOLLOWER_OF_CREATOR", "SELF_ONLY"}
var youtubeWho = []string{"public", "unlisted", "private"}
var businessButtons = []string{"", "LEARN_MORE", "BOOK", "ORDER", "SHOP", "SIGN_UP", "CALL"}

// titleOf takes the first line of the text if there is no title.
func titleOf(o *netOptions, text string, most int) string {
	t, _, _ := strings.Cut(strings.TrimSpace(text), "\n")
	return strings.TrimSpace(cutRunes(first(strings.TrimSpace(o.Title), t), most))
}

// fitsNet says whether a network will take this post, before anyone waits for the publishing time.
func (s *Server) fitsNet(in *postIn, kind, text string, o *netOptions, files []*mediaFile) error {
	name, films := channelNames[kind], 0
	for _, f := range files {
		if f.film() {
			films++
		} else if !strings.HasPrefix(f.Mime, "image/") {
			return badField("files", "Use pictures and videos.")
		}
	}
	n := len([]rune(text))
	most := func(m int, t string) error {
		return badField("text", name+" allows "+t+" characters.")
	}
	switch {
	case in.Kind == "story":
		return badField("channels", "Stories are for Facebook and Instagram only.")
	case in.Kind == "reel" && (len(files) != 1 || films != 1):
		return badField("files", "A reel is one video.")
	}
	switch kind {
	case "linkedin":
		if text == "" && len(files) == 0 && in.Link == "" {
			return badField("text", "Write something first.")
		}
		if n > 3000 {
			return most(3000, "3,000")
		}
		if films > 0 && len(files) > 1 {
			return badField("files", "LinkedIn takes one video, or several pictures, but not both.")
		}
		if len(files) > 20 {
			return badField("files", "LinkedIn takes 20 pictures at most.")
		}
		for _, f := range files {
			if f.Mime == "image/webp" {
				return badField("files", "LinkedIn does not take WebP pictures. Use JPG or PNG.")
			}
		}
	case "tiktok":
		if len(files) == 0 || films > 0 && len(files) > 1 || len(files) > 35 {
			return badField("files", "TikTok takes one video, or up to 35 pictures.")
		}
		if films > 0 && n > 2200 {
			return most(2200, "2,200")
		} else if n > 4000 {
			return most(4000, "4,000")
		}
		if !slices.Contains(tiktokWho, o.Who) {
			return badField("who", "Choose who can see it on TikTok.")
		}
		if o.Partner && o.Who == "SELF_ONLY" {
			return badField("who", "A paid partnership cannot be private on TikTok.")
		}
	case "youtube":
		if len(files) != 1 || films != 1 {
			return badField("files", "YouTube needs exactly one video.")
		}
		if t := titleOf(o, text, 1000); t == "" {
			return badField("title", "YouTube needs a title.")
		} else if o.Title != "" && len([]rune(o.Title)) > 100 {
			return badField("title", "A title on YouTube has 100 characters at most.")
		} else if strings.ContainsAny(o.Title+text, "<>") {
			return badField("text", "YouTube does not take the signs < and >.")
		}
		if len(withLink(&postJob{Text: text, Link: in.Link})) > 5000 {
			return most(5000, "5,000")
		}
		if o.Who != "" && !slices.Contains(youtubeWho, o.Who) {
			return badField("who", "Choose who can see it on YouTube.")
		}
	case "business":
		if text == "" {
			return badField("text", "Google needs a text.")
		}
		if n > 1500 {
			return most(1500, "1,500")
		}
		if films > 0 || len(files) > 1 {
			return badField("files", "Google Business takes one picture and no video.")
		}
		for _, f := range files {
			if f.Mime != "image/jpeg" && f.Mime != "image/png" {
				return badField("files", "Google Business takes JPG and PNG pictures.")
			}
		}
		if !slices.Contains(businessButtons, o.Button) {
			return badField("button", "Choose a button.")
		}
		if o.Button != "" && o.Button != "CALL" && in.Link == "" {
			return badField("link", "The button needs a link.")
		}
	}
	return nil
}

// ── publishing ──

// errStill means that the network is still working on a post. We ask again later.
var errStill = errors.New("still working")

func (s *Server) toChannel(ctx context.Context, j *postJob) (string, error) {
	c, err := s.channel(ctx, j.Company, j.Net)
	if err != nil {
		return "", errors.New("This channel is switched off.")
	}
	tok, err := s.channelToken(ctx, c)
	if err != nil {
		return "", err
	}
	files, err := s.filesOf(ctx, j)
	if err != nil {
		return "", err
	}
	var o netOptions
	json.Unmarshal(j.Options, &o)
	switch c.Kind {
	case "linkedin":
		return s.toLinkedIn(ctx, tok, c, j, &o, files)
	case "tiktok":
		return s.toTikTok(ctx, tok, j, &o, files)
	case "youtube":
		return s.toYouTube(ctx, tok, j, &o, files[0])
	}
	return s.toBusiness(ctx, tok, c, j, &o, files)
}

// netPut sends a part of a file to the address that a network gave us for it.
func (s *Server) netPut(ctx context.Context, who, to, host, tok string, part io.Reader, size int64, head map[string]string) (http.Header, any, error) {
	u, err := url.Parse(to)
	own, _ := url.Parse(s.Cfg.NetTestHost)
	if err != nil || !(own.Host != "" && u.Host == own.Host) && (u.Scheme != "https" || !strings.HasSuffix(u.Hostname(), host)) {
		return nil, nil, errors.New(who + " gave an address for the file that we do not trust.")
	}
	r, err := http.NewRequestWithContext(ctx, "PUT", to, part)
	if err != nil {
		return nil, nil, err
	}
	r.ContentLength = size
	if tok != "" {
		r.Header.Set("Authorization", "Bearer "+tok)
	}
	for k, v := range head {
		r.Header.Set(k, v)
	}
	res, err := s.Out.HTTP(10 * time.Minute).Do(r)
	if err != nil {
		return nil, nil, errors.New(who + " did not take the file: the connection broke off.")
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	var x any
	json.Unmarshal(b, &x)
	if res.StatusCode >= 300 {
		return nil, nil, &crmErr{Code: 400, Text: who + " did not take the file" + map[bool]string{true: ": " + cutRunes(crmWhy()(x), 300), false: "."}[crmWhy()(x) != ""]}
	}
	return res.Header, x, nil
}

// openFile opens a file for sending.
func (s *Server) openFile(f *mediaFile) (*os.File, int64, error) {
	o, err := os.Open(s.mediaPath(f.Token))
	if err != nil {
		return nil, 0, errors.New("A file of this post was deleted.")
	}
	i, err := o.Stat()
	if err != nil {
		o.Close()
		return nil, 0, err
	}
	return o, i.Size(), nil
}

var liSigns = regexp.MustCompile(`[\\|{}@\[\]()<>*_~]`)
var liHash = regexp.MustCompile(`#([\p{L}\p{N}]*)`)

// liText masks the signs that mean something to LinkedIn. Without it, a text ends at its first bracket. Hashtags stay.
func liText(t string) string {
	t = liSigns.ReplaceAllString(t, `\$0`)
	return liHash.ReplaceAllStringFunc(t, func(m string) string {
		if m == "#" {
			return `\#`
		}
		return m
	})
}

func (s *Server) toLinkedIn(ctx context.Context, tok string, c *netChannel, j *postJob, o *netOptions, files []*mediaFile) (string, error) {
	w, owner := s.linkedin(tok), "urn:li:organization:"+c.Remote
	picture := func(f *mediaFile) (string, error) {
		x, err := w.do(ctx, "POST", "/rest/images?action=initializeUpload", M{"initializeUploadRequest": M{"owner": owner}})
		if err != nil {
			return "", err
		}
		b, size, err := s.openFile(f)
		if err != nil {
			return "", err
		}
		defer b.Close()
		_, _, err = s.netPut(ctx, "LinkedIn", flow.Pick(x, "value.uploadUrl"), ".linkedin.com", tok, b, size, nil)
		return flow.Pick(x, "value.image"), err
	}
	in := M{"author": owner, "commentary": liText(j.Text), "visibility": "PUBLIC", "distribution": M{"feedDistribution": "MAIN_FEED", "targetEntities": []M{}, "thirdPartyDistributionChannels": []M{}}, "lifecycleState": "PUBLISHED", "isReshareDisabledByAuthor": false}
	if len(files) > 0 {
		in["commentary"] = liText(withLink(j))
	}
	switch {
	case len(files) == 1 && files[0].film():
		v, err := s.linkedinFilm(ctx, w, tok, owner, files[0])
		if err != nil {
			return "", err
		}
		in["content"] = M{"media": M{"id": v, "title": first(titleOf(o, j.Text, 200), "Video")}}
	case len(files) == 1:
		p, err := picture(files[0])
		if err != nil {
			return "", err
		}
		in["content"] = M{"media": M{"id": p}}
	case len(files) > 1:
		l := []M{}
		for _, f := range files {
			p, err := picture(f)
			if err != nil {
				return "", err
			}
			l = append(l, M{"id": p})
		}
		in["content"] = M{"multiImage": M{"images": l}}
	case j.Link != "": // LinkedIn does not look at the page itself
		u, _ := url.Parse(j.Link)
		in["content"] = M{"article": M{"source": j.Link, "title": first(titleOf(o, "", 200), u.Hostname())}}
	}
	if _, err := w.do(ctx, "POST", "/rest/posts", in); err != nil {
		return "", err
	}
	return first(w.got.Get("X-Restli-Id"), "unknown"), nil
}

func (s *Server) linkedinFilm(ctx context.Context, w *crmWeb, tok, owner string, f *mediaFile) (string, error) {
	b, size, err := s.openFile(f)
	if err != nil {
		return "", err
	}
	defer b.Close()
	x, err := w.do(ctx, "POST", "/rest/videos?action=initializeUpload", M{"initializeUploadRequest": M{"owner": owner, "fileSizeBytes": size, "uploadCaptions": false, "uploadThumbnail": false}})
	if err != nil {
		return "", err
	}
	var up struct {
		Value struct {
			Video string
			Token string `json:"uploadToken"`
			Parts []struct {
				URL   string `json:"uploadUrl"`
				First int64  `json:"firstByte"`
				Last  int64  `json:"lastByte"`
			} `json:"uploadInstructions"`
		}
	}
	raw, _ := json.Marshal(x)
	if json.Unmarshal(raw, &up) != nil || up.Value.Video == "" || len(up.Value.Parts) == 0 {
		return "", errors.New("LinkedIn did not say where to send the video.")
	}
	ids := []string{}
	for _, p := range up.Value.Parts {
		n := min(p.Last, size-1) - p.First + 1
		if p.First < 0 || n <= 0 {
			return "", errors.New("LinkedIn asked for a part of the video that does not exist.")
		}
		h, _, err := s.netPut(ctx, "LinkedIn", p.URL, ".linkedin.com", tok, io.NewSectionReader(b, p.First, n), n, map[string]string{"Content-Type": "application/octet-stream"})
		if err != nil {
			return "", err
		}
		ids = append(ids, strings.Trim(h.Get("ETag"), `"`))
	}
	if _, err = w.do(ctx, "POST", "/rest/videos?action=finalizeUpload", M{"finalizeUploadRequest": M{"video": up.Value.Video, "uploadToken": up.Value.Token, "uploadedPartIds": ids}}); err != nil {
		return "", err
	}
	return up.Value.Video, untilDone(ctx, 3*time.Second, func() (bool, error) {
		x, err := w.do(ctx, "GET", "/rest/videos/"+url.PathEscape(up.Value.Video), nil)
		if err != nil {
			return false, err
		}
		if flow.Pick(x, "status") == "PROCESSING_FAILED" {
			return false, errors.New("LinkedIn could not use this video. " + flow.Pick(x, "processingFailureReason"))
		}
		return flow.Pick(x, "status") == "AVAILABLE", nil
	})
}

// untilDone asks again and again until something is done.
func untilDone(ctx context.Context, d time.Duration, done func() (bool, error)) error {
	for {
		if ok, err := done(); ok || err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return errors.New("The network needed too long for this file. Try again.")
		case <-time.After(d):
		}
	}
}

// What TikTok says, in words that help.
var tiktokWhy = map[string]string{
	"unaudited_client_can_only_post_to_private_accounts": "TikTok has not approved the app yet. Until then it takes posts of private accounts only, and only you can see them.",
	"spam_risk_too_many_posts":                           "TikTok takes no more posts of this account today.", "spam_risk_user_banned_from_posting": "TikTok does not let this account post at the moment.",
	"reached_active_user_cap": "Too many accounts posted through this app today. Try again tomorrow.", "url_ownership_unverified": "TikTok fetches pictures only from an address that is confirmed in the app. The address of this server is not confirmed yet.",
	"privacy_level_option_mismatch": "TikTok does not offer this choice of who can see it for the account. Choose another one.",
	"file_format_check_failed":      "TikTok cannot use the format of this file.", "duration_check_failed": "The video is too long or too short for TikTok.", "frame_rate_check_failed": "TikTok cannot use the frame rate of this video.", "picture_size_check_failed": "TikTok cannot use a file of this size.",
	"auth_removed": "Somebody took back our access at TikTok. Sign in again.", "video_pull_failed": "TikTok could not fetch the file from our server.", "photo_pull_failed": "TikTok could not fetch the pictures from our server.",
}

// tiktok asks the posting API. It answers with data and an error that may be “ok”.
func (s *Server) tiktok(ctx context.Context, tok, method, path string, in any) (map[string]any, error) {
	x, err := s.netWeb("TikTok", "ttopen", tok, "error.message").do(ctx, method, path, in)
	if err != nil {
		var e *crmErr
		if errors.As(err, &e) {
			for k, v := range tiktokWhy {
				if strings.Contains(e.Text, k) {
					e.Text = v
				}
			}
		}
		return nil, err
	}
	if c := flow.Pick(x, "error.code"); c != "" && c != "ok" {
		e := &crmErr{Code: 400, Text: first(tiktokWhy[c], "TikTok said: "+cutRunes(first(flow.Pick(x, "error.message"), c), 300))}
		if c == "rate_limit_exceeded" {
			e.Code = 429
		} else if c == "internal_error" || c == "internal" {
			e.Code = 503
		}
		return nil, e
	}
	m, _ := x.(map[string]any)
	d, _ := m["data"].(map[string]any)
	return d, nil
}

func (s *Server) tiktokCreator(ctx context.Context, tok string) (map[string]any, error) {
	return s.tiktok(ctx, tok, "POST", "/v2/post/publish/creator_info/query/", M{})
}

func (s *Server) toTikTok(ctx context.Context, tok string, j *postJob, o *netOptions, files []*mediaFile) (string, error) {
	box := j.Container
	if box == "" {
		c, err := s.tiktokCreator(ctx, tok)
		if err != nil {
			return "", err
		}
		ok := false
		who, _ := c["privacy_level_options"].([]any)
		for _, x := range who {
			ok = ok || x == o.Who
		}
		if !ok {
			return "", errors.New(tiktokWhy["privacy_level_option_mismatch"])
		}
		text := withLink(j)
		info := M{"privacy_level": o.Who, "disable_comment": !o.Comments || c["comment_disabled"] == true, "brand_content_toggle": o.Partner, "brand_organic_toggle": o.Own}
		var up map[string]any
		film := files[0].film()
		if film {
			info["title"], info["disable_duet"], info["disable_stitch"] = text, !o.Duet || c["duet_disabled"] == true, !o.Stitch || c["stitch_disabled"] == true
			b, size, err := s.openFile(files[0])
			if err != nil {
				return "", err
			}
			defer b.Close()
			// One piece up to 64 MB. After that pieces of 32 MB, where the last one takes the rest.
			chunk, n := size, int64(1)
			if size > 64<<20 {
				chunk, n = 32<<20, size/(32<<20)
			}
			if up, err = s.tiktok(ctx, tok, "POST", "/v2/post/publish/video/init/", M{"post_info": info, "source_info": M{"source": "FILE_UPLOAD", "video_size": size, "chunk_size": chunk, "total_chunk_count": n}}); err != nil {
				return "", err
			}
			for i := int64(0); i < n; i++ {
				from, to := i*chunk, (i+1)*chunk
				if i == n-1 {
					to = size
				}
				if _, _, err = s.netPut(ctx, "TikTok", flow.Pick(up, "upload_url"), ".tiktokapis.com", "", io.NewSectionReader(b, from, to-from), to-from,
					map[string]string{"Content-Type": files[0].Mime, "Content-Range": "bytes " + itoa(from) + "-" + itoa(to-1) + "/" + itoa(size)}); err != nil {
					return "", err
				}
			}
		} else {
			info["description"], info["title"], info["auto_add_music"] = text, titleOf(o, "", 90), true
			l := []string{}
			for _, f := range files {
				if f, err = s.jpegOf(ctx, j.Company, f, 1080); err != nil {
					return "", err
				}
				l = append(l, f.URL)
			}
			if up, err = s.tiktok(ctx, tok, "POST", "/v2/post/publish/content/init/", M{"media_type": "PHOTO", "post_mode": "DIRECT_POST", "post_info": info, "source_info": M{"source": "PULL_FROM_URL", "photo_images": l, "photo_cover_index": 0}}); err != nil {
				return "", err
			}
		}
		if box = flow.Pick(up, "publish_id"); box == "" {
			return "", errors.New("TikTok did not say if it took the post. Look at the account before you try again.")
		}
		if _, err = s.DB.Sys.Exec(ctx, "UPDATE post_targets SET container=$2 WHERE id=$1", j.Row, box); err != nil {
			return "", err
		}
	}
	// TikTok checks it, which can take minutes.
	ext := box
	short, stop := context.WithTimeout(ctx, 2*time.Minute)
	defer stop()
	for {
		x, err := s.tiktok(ctx, tok, "POST", "/v2/post/publish/status/fetch/", M{"publish_id": box})
		if err != nil {
			if _, later := crmLater(err); later {
				return "", errStill
			}
			return "", err
		}
		switch flow.Pick(x, "status") {
		case "PUBLISH_COMPLETE":
			return first(flow.Pick(x, "publicaly_available_post_id.0"), ext), nil
		case "FAILED":
			why := flow.Pick(x, "fail_reason")
			return "", errors.New(first(tiktokWhy[why], "TikTok could not publish it: "+strings.ReplaceAll(why, "_", " ")+"."))
		}
		select {
		case <-short.Done():
			return "", errStill
		case <-time.After(4 * time.Second):
		}
	}
}

func (s *Server) toYouTube(ctx context.Context, tok string, j *postJob, o *netOptions, f *mediaFile) (string, error) {
	b, size, err := s.openFile(f)
	if err != nil {
		return "", err
	}
	defer b.Close()
	w := s.netWeb("YouTube", "gapi", tok, "error.errors.0.message")
	w.head["X-Upload-Content-Length"], w.head["X-Upload-Content-Type"] = itoa(size), f.Mime
	tags := []string{}
	for _, m := range liHash.FindAllStringSubmatch(j.Text, 15) {
		if m[1] != "" {
			tags = append(tags, m[1])
		}
	}
	if _, err = w.do(ctx, "POST", "/upload/youtube/v3/videos?uploadType=resumable&part=snippet,status", M{"snippet": M{"title": titleOf(o, j.Text, 100), "description": withLink(j), "tags": tags},
		"status": M{"privacyStatus": first(o.Who, "public"), "selfDeclaredMadeForKids": o.Kids}}); err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "quota") {
			return "", errors.New("YouTube takes no more videos through this app today. Try again tomorrow.")
		}
		return "", err
	}
	_, x, err := s.netPut(ctx, "YouTube", w.got.Get("Location"), ".googleapis.com", tok, b, size, map[string]string{"Content-Type": f.Mime})
	if err != nil {
		return "", err
	}
	if n := flow.Pick(x, "id"); n != "" {
		return n, nil
	}
	return "", errors.New("YouTube did not say if it took the video. Look at the channel before you try again.")
}

func (s *Server) toBusiness(ctx context.Context, tok string, c *netChannel, j *postJob, o *netOptions, files []*mediaFile) (string, error) {
	in := M{"summary": j.Text, "topicType": "STANDARD"}
	if len(files) > 0 {
		in["media"] = []M{{"mediaFormat": "PHOTO", "sourceUrl": files[0].URL}}
	}
	if o.Button == "CALL" {
		in["callToAction"] = M{"actionType": "CALL"}
	} else if j.Link != "" {
		in["callToAction"] = M{"actionType": first(o.Button, "LEARN_MORE"), "url": j.Link}
	}
	x, err := s.netWeb("Google", "gbiz", tok, "error.details.0.errorDetails.0.message").do(ctx, "POST", "/v4/"+c.Remote+"/localPosts", in)
	if err != nil {
		return "", err
	}
	if flow.Pick(x, "state") == "REJECTED" {
		return "", errors.New("Google refused this post, because it is against its rules.")
	}
	return flow.Pick(x, "name"), nil
}

// ── reviews on Google ──

var googleStars = map[string]int{"ONE": 1, "TWO": 2, "THREE": 3, "FOUR": 4, "FIVE": 5}

func (s *Server) reviewTick(ctx context.Context) {
	rows, err := s.DB.Sys.Query(ctx, "UPDATE net_channels SET looked_at=now() WHERE id IN (SELECT n.id FROM net_channels n JOIN companies c ON c.id=n.company_id WHERE n.kind='business' AND n.enabled AND n.login_id IS NOT NULL AND c.status<>'suspended' AND (n.looked_at IS NULL OR n.looked_at<now()-interval '15 minutes') ORDER BY n.looked_at NULLS FIRST LIMIT 20) RETURNING id,company_id,looked_at IS NULL")
	if err != nil {
		slog.Error("reviews on Google", "err", err)
		return
	}
	type place struct {
		ID, Company int64
		New         bool
	}
	l, _ := pgx.CollectRows(rows, pgx.RowToStructByPos[place])
	for _, x := range l {
		c, err := s.channel(ctx, x.Company, x.ID)
		if err != nil {
			continue
		}
		why := ""
		if err = s.googleReviews(ctx, c); err != nil {
			why = cutRunes(netSay(err).Error(), 300)
		}
		s.DB.Sys.Exec(ctx, "UPDATE net_channels SET problem=$2 WHERE id=$1", x.ID, why)
	}
}

func (s *Server) googleReviews(ctx context.Context, c *netChannel) error {
	tok, err := s.channelToken(ctx, c)
	if err != nil {
		return err
	}
	w, page, had := s.netWeb("Google", "gbiz", tok), "", 0
	s.DB.Sys.QueryRow(ctx, "SELECT count(*) FROM reviews WHERE channel_id=$1", c.ID).Scan(&had)
	for n := 0; n < 40; n++ {
		x, err := w.do(ctx, "GET", "/v4/"+c.Remote+"/reviews?pageSize=50&orderBy="+url.QueryEscape("updateTime desc")+"&pageToken="+url.QueryEscape(page), nil)
		if err != nil {
			return err
		}
		m, _ := x.(map[string]any)
		rows, _ := m["reviews"].([]any)
		news := 0
		for _, r := range rows {
			at, err := time.Parse(time.RFC3339, flow.Pick(r, "createTime"))
			stars, ext := googleStars[flow.Pick(r, "starRating")], flow.Pick(r, "reviewId")
			if stars == 0 || err != nil || ext == "" {
				continue
			}
			var row int64
			var fresh bool
			// An answer that was written at Google comes along. One that we wrote is there already.
			if err = s.DB.Sys.QueryRow(ctx, `INSERT INTO reviews AS v(company_id,channel_id,name,stars,text,status,source,external_id,at,reply,replied_at) VALUES($1,$2,$3,$4,$5,'shown','google',$6,$7,$8,CASE WHEN $8<>'' THEN coalesce(nullif($9,'')::timestamptz,now()) END)
				ON CONFLICT (company_id,source,external_id) WHERE external_id<>'' DO UPDATE SET channel_id=excluded.channel_id,name=excluded.name,stars=excluded.stars,text=excluded.text,reply=excluded.reply,replied_at=coalesce(v.replied_at,excluded.replied_at)
				WHERE (v.stars,v.text,v.name,v.reply,v.channel_id) IS DISTINCT FROM (excluded.stars,excluded.text,excluded.name,excluded.reply,excluded.channel_id) RETURNING id,xmax=0`,
				c.Company, c.ID, first(cutRunes(flow.Pick(r, "reviewer.displayName"), 200), "Somebody on Google"), stars, cutRunes(flow.Pick(r, "comment"), 4000), ext, at, cutRunes(flow.Pick(r, "reviewReply.comment"), 4000), flow.Pick(r, "reviewReply.updateTime")).Scan(&row, &fresh); db.NotFound(err) {
				continue
			} else if err != nil {
				return err
			}
			news++
			if fresh && time.Since(at) < 48*time.Hour {
				s.reviewCame(c.Company, row, 0, "", stars, flow.Pick(r, "comment"), "google")
			}
		}
		if news > 0 {
			s.changed("reviews", c.Company)
		}
		// The newest come first: a page without anything new means that we know the rest.
		if page = flow.Pick(x, "nextPageToken"); page == "" || had > 0 && news == 0 {
			return nil
		}
	}
	return nil
}

// googleAnswer puts our answer below a review on Google, or takes it away.
func (s *Server) googleAnswer(ctx context.Context, company, channel int64, ext, text string) error {
	c, err := s.channel(ctx, company, channel)
	if err != nil {
		return bad("This place is switched off under Channels.")
	}
	tok, err := s.channelToken(ctx, c)
	if err != nil {
		return netSay(err)
	}
	w, at := s.netWeb("Google", "gbiz", tok), "/v4/"+c.Remote+"/reviews/"+url.PathEscape(ext)+"/reply"
	if text == "" {
		var e *crmErr
		if _, err = w.do(ctx, "DELETE", at, nil); errors.As(err, &e) && e.Code == 404 {
			err = nil // there was none
		}
	} else {
		_, err = w.do(ctx, "PUT", at, M{"comment": text})
	}
	return netSay(err)
}

func (j *postJob) who() string { return first(channelNames[j.Channel], j.Channel) }

func (j *postJob) target() M {
	if j.Net != 0 {
		return M{"channel_id": j.Net}
	}
	return M{"account_id": j.Account}
}

func optionsOf(raw json.RawMessage) (*netOptions, error) {
	o := &netOptions{}
	if len(raw) > 0 && json.Unmarshal(raw, o) != nil {
		return nil, badField("options", "The choices for this channel are not valid.")
	}
	o.Title = strings.TrimSpace(o.Title)
	return o, nil
}
