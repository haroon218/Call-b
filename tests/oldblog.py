"""Two blogs somewhere else, for netmock: /oldwp is WordPress with 23 articles, /oldrss is a page that names its feed. They hold what real ones hold: scripts, links to each other, pictures, "read more" marks."""
import base64, html
PNG = base64.b64decode("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg=="); AT = "http://127.0.0.1:9900"
def text(i): return f'<!-- wp:paragraph --><p class="wp-block-x" style="color:red">Old article {i} about wood. <a href="{AT}/oldwp/2024/03/old-{i % 23 + 1}/">Read the next one</a></p><script>track()</script><img src="{AT}/oldwp/pic-{i % 2}.png" class="alignleft" onload="x()">' + f"<p>{'It is long enough to be read. ' * 6}</p>"
def serve(p, q):
    """Answers with code, body, kind."""
    if p.endswith(".png"): return 200, PNG, "image/png"
    if p == "/oldwp/wp-json/wp/v2/posts":
        n, size = int(q.get("page", 1)), int(q.get("per_page", 10)); l = list(range(1, 24))[(n - 1) * size:n * size]
        if not l: return 400, {"code": "rest_post_invalid_page_number"}, "application/json"
        return 200, [{"id": i, "link": f"{AT}/oldwp/2024/03/old-{i}/", "date_gmt": f"2024-03-{i:02d}T08:00:00", "title": {"rendered": f"Oil &amp; wax {i}"}, "content": {"rendered": text(i)}, "excerpt": {"rendered": "<p>All about wood [&hellip;]</p>"},
                      "_embedded": {"author": [{"name": "Omar Old"}], "wp:featuredmedia": [{"source_url": f"{AT}/oldwp/pic-main.png"}], "wp:term": [[{"name": "Wood &amp; care", "taxonomy": "category"}], [{"name": "oil", "taxonomy": "post_tag"}]]}} for i in l], "application/json"
    if p == "/oldrss/": return 200, f'<html><head><link rel="alternate" type="application/rss+xml" href="{AT}/oldrss/comments"><link rel="alternate" type="application/rss+xml" href="/oldrss/news.xml"></head></html>', "text/html"
    if p == "/oldrss/news.xml":
        one = lambda i: f"<item><title>Feed {i}</title><link>{AT}/oldrss/feed-{i}</link><pubDate>Tue, 05 Mar 2024 08:00:00 GMT</pubDate><dc:creator>Rss Rida</dc:creator><category>News</category><category>oak</category><description>Short {i}</description><content:encoded>{html.escape(text(i))}</content:encoded></item>"
        return 200, '<?xml version="1.0"?><rss version="2.0" xmlns:content="http://purl.org/rss/1.0/modules/content/" xmlns:dc="http://purl.org/dc/elements/1.1/"><channel><title>x</title>' + "".join(map(one, (1, 2))) + "</channel></rss>", "application/rss+xml"
    return 404, "<h1>Not here</h1>", "text/html"
