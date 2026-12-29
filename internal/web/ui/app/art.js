// Posters and wide pictures of movies and shows, which the server gets from
// TMDB, Radarr or Sonarr. Not every disc has one.
import { esc, isTV } from './lib.js';

// Pictures there are none of, and until when that is taken as said.
const none = {};
export const lost = src => { none[src] = Date.now() + 600000; };

// artURL is where a picture of what is on a disc is, '' when there is none.
// picture is poster (2:3) or backdrop (16:9).
export const artURL = (j, picture = 'poster') => {
  const id = j?.identity;
  if (!id?.tmdb_id && !id?.tvdb_id) return '';
  const url = `/api/art?${new URLSearchParams({ kind: isTV(j) ? 'tv' : 'movie', tmdb_id: id.tmdb_id || 0, tvdb_id: id.tvdb_id || 0, picture })}`;
  return none[url] > Date.now() ? '' : url;
};
// hue is a color of its own for a disc without a picture.
export const hue = text => { let n = 7; for (const c of text) n = (n * 31 + c.codePointAt(0)) % 360; return n; };
// art is a picture over the title, which is what shows without one. Its name
// is written next to it wherever it is used, so it is not read out.
export const art = (j, title, picture = 'poster', cls = '') => {
  const url = artURL(j, picture);
  return `<span class="art ${picture} ${cls}" style="--h:${hue(title)}" aria-hidden="true"><b>${esc(title)}</b>${url ? `<img src="${esc(url)}" alt="" loading="lazy" decoding="async">` : ''}</span>`;
};
