// Warm up the songs you are likely to play, so a click starts at once: the top
// search results, and whatever the pointer rests on or presses. The server only
// looks up the audio link (nothing is downloaded). Loaded after app.js.
(() => {
  const seen = new Map(), FRESH = 30 * 60 * 1000;
  function warm(t) {
    if (!t || !t.id || !navigator.onLine || (cur() && cur().id === t.id)) return;
    if (Date.now() - (seen.get(t.id) || 0) < FRESH) return;
    seen.set(t.id, Date.now());
    fetch(`/api/prefetch/${t.id}?fmt=${fmt}&t=${encodeURIComponent(t.title || '')}&a=${encodeURIComponent(t.artist || '')}`).catch(() => seen.delete(t.id));
  }
  const songAt = el => {
    const r = el && itemOf(el);
    return r && r.it && (el.matches('.row') || r.it.type === 'song') ? r.it : null;
  };
  const find = target => target && target.closest && target.closest('.row[data-id], [data-card]');

  document.addEventListener('pointerdown', e => warm(songAt(find(e.target))), true);
  let over = null, timer = 0;
  document.addEventListener('pointerover', e => {
    if (e.pointerType !== 'mouse') return;
    const el = find(e.target); if (el === over) return;
    over = el; clearTimeout(timer);
    if (el) timer = setTimeout(() => warm(songAt(el)), 350);
  });

  let deb = 0;
  new MutationObserver(() => {
    if (routeName !== 'search') return;
    clearTimeout(deb);
    deb = setTimeout(() => [...document.querySelectorAll('#view .topres, #view .row[data-id]')].slice(0, 2).forEach(el => warm(songAt(el))), 700);   // only once typing has settled
  }).observe(document.getElementById('view'), { childList: true, subtree: true });
})();
