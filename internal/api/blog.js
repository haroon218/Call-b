// Small things on the pages of a blog. Everything can be read without it.
(() => {
  const me = document.currentScript, d = me.dataset;
  for (const b of document.querySelectorAll('[data-copy]')) {
    if (!navigator.clipboard) continue;
    b.hidden = false;
    b.onclick = async () => {
      await navigator.clipboard.writeText(b.dataset.copy);
      const was = b.textContent;
      b.textContent = b.dataset.done;
      setTimeout(() => (b.textContent = was), 2000);
    };
  }
  for (const v of document.querySelectorAll('.video[data-frame]')) {
    v.querySelector('a').onclick = (e) => {
      e.preventDefault();
      const f = document.createElement('iframe');
      f.src = v.dataset.frame;
      f.title = v.querySelector('b').textContent;
      f.allow = 'autoplay; fullscreen; picture-in-picture';
      f.allowFullscreen = true;
      v.replaceChildren(f);
    };
  }
  // Somebody has read an article when the page was looked at long enough and most of the text went by.
  const text = document.querySelector('.text');
  if (!d.id || !text) return;
  const words = text.textContent.trim().split(/\s+/).length;
  const need = Math.max(5, Math.min(45, words / 12));
  let secs = 0, far = 0;
  const see = () => {
    const r = text.getBoundingClientRect();
    far = Math.max(far, (innerHeight - r.top) / r.height);
  };
  addEventListener('scroll', see, { passive: true });
  see();
  const t = setInterval(() => {
    if (document.visibilityState === 'visible') secs++;
    if (secs < need || far < 0.6) return;
    clearInterval(t);
    navigator.sendBeacon(`/blog-read/${d.id}?w=${encodeURIComponent(d.way || '')}&s=${encodeURIComponent(d.source || '')}`);
  }, 1000);
})();
