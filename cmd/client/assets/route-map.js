'use strict';

function locationAt(points, time) {
  let lo = 0, hi = points.length;
  while (lo < hi) {
    const mid = (lo + hi) >>> 1;
    if (points[mid][0] < time) lo = mid + 1;
    else hi = mid;
  }
  const a = points[lo - 1], b = points[lo];
  if (a && b && b[0] - a[0] <= 3) {
    const t = (time - a[0]) / (b[0] - a[0]);
    return [a[1] + t * (b[1] - a[1]), a[2] + t * (b[2] - a[2])];
  }
  if (a && time - a[0] <= 1) return a.slice(1);
  if (b && b[0] - time <= 1) return b.slice(1);
  return null;
}

function showRoute(element) {
  const track = JSON.parse(element.dataset.track);
  element.removeAttribute('data-track');
  const map = L.map(element, { scrollWheelZoom: false, maxZoom: 19 });
  const lines = [];
  let previous, lastSegment;
  for (const [number, part] of Object.entries(track)) {
    for (const [time, lat, lon] of part.points) {
      if (previous === undefined || time < previous || time - previous > 3 || +number > lastSegment + 1) lines.push([]);
      lines.at(-1).push([lat, lon]);
      previous = time;
      lastSegment = +number;
    }
  }
  const path = L.polyline(lines, { color: '#1595f6', weight: 5 }).addTo(map);
  for (const line of lines) {
    if (line.length === 1) L.circleMarker(line[0], { radius: 3 }).addTo(map);
  }
  const fit = () => map.fitBounds(path.getBounds(), { padding: [28, 28], maxZoom: 17 });
  fit();
  document.querySelector('#fit-track').onclick = fit;
  const tiles = L.tileLayer('https://tile.openstreetmap.org/{z}/{x}/{y}.png', {
    attribution: '&copy; <a href="https://www.openstreetmap.org/copyright">OpenStreetMap</a> contributors',
    maxZoom: 19,
  });
  document.querySelector('#map-tiles').onchange = e => e.target.checked ? tiles.addTo(map) : tiles.remove();

  const video = document.querySelector('video');
  if (!video) return;
  const status = document.querySelector('#map-status');
  const car = L.circleMarker([0, 0], { className: 'car-position', color: '#fff', fillColor: '#e74632', fillOpacity: 1, radius: 8 });
  function update() {
    const part = track[video.dataset.segment];
    const origin = part?.origins?.[video.dataset.camera];
    const pos = part && video.readyState && locationAt(part.points, (origin ?? part.start) + video.currentTime);
    if (pos) {
      car.setLatLng(pos).addTo(map);
      status.textContent = origin == null ? 'Approximate position' : 'Video position';
    } else {
      car.remove();
      status.textContent = video.readyState ? 'No GPS fix at this time' : 'Recorded GPS path';
    }
  }
  for (const event of ['timeupdate', 'seeked', 'loadedmetadata', 'emptied']) video.addEventListener(event, update);
  update();
}

document.addEventListener('htmx:afterSwap', event => {
  const element = event.detail.target.querySelector('#route-map[data-track]');
  if (element) showRoute(element);
});
