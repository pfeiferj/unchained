import { Input, BufferSource, BlobSource, MP4, VideoSampleSink, VideoSampleSource, MPEG_TS, EncodedPacketSink, EncodedPacket, Output,
  Mp4OutputFormat, BufferTarget, EncodedVideoPacketSource } from 'mediabunny';
import { iterateNalUnitsInAnnexB, concatNalUnitsInAnnexB, parseHevcSps } from './node_modules/mediabunny/dist/modules/src/codec-data.js';

// Raw openpilot HEVC has no container timestamps. Group slices by first_slice_segment_in_pic_flag.
async function writeHEVC(data, source) {
  let units = [], picture = false, key = false, config, frame = 0;
  async function flush() {
    const packet = new EncodedPacket(concatNalUnitsInAnnexB(units), key ? 'key' : 'delta', frame / 20, 1 / 20);
    await source.add(packet, frame === 0 ? { decoderConfig: config } : undefined);
    units = [];
    picture = false;
    frame++;
  }
  for (const { offset, length } of iterateNalUnitsInAnnexB(data)) {
    const unit = data.subarray(offset, offset + length);
    const type = (unit[0] >> 1) & 63;
    const first = type < 32 && (unit[2] & 128);
    if (picture && (first || (type >= 32 && type <= 35) || type === 39)) await flush();
    if (type === 33 && !config) {
      const sps = parseHevcSps(unit);
      config = { codec: 'hev1.1.6.L120.B0', codedWidth: sps.displayWidth, codedHeight: sps.displayHeight };
    }
    if (first) {
      picture = true;
      key = type >= 16 && type <= 23;
    }
    units.push(unit);
  }
  if (picture) await flush();
}

async function remux(data, ts) {
  const output = new Output({ format: new Mp4OutputFormat(), target: new BufferTarget() });
  const input = ts && new Input({ formats: [MPEG_TS], source: new BufferSource(data) });
  const track = input && await input.getPrimaryVideoTrack();
  const source = new EncodedVideoPacketSource(ts ? await track.getCodec() : 'hevc');
  output.addVideoTrack(source);
  await output.start();
  if (ts) {
    const sink = new EncodedPacketSink(track);
    const decoderConfig = await track.getDecoderConfig();
    let start;
    for await (const packet of sink.packets()) {
      start ??= packet.timestamp;
      await source.add(packet.clone({ timestamp: packet.timestamp - start }), { decoderConfig });
    }
    input.dispose();
  } else {
    await writeHEVC(data, source);
  }
  await output.finalize();
  return new Blob([output.target.buffer], { type: 'video/mp4' });
}

const camera = document.querySelector('#camera');
const segment = document.querySelector('#segment');
const video = document.querySelector('video');
const message = document.querySelector('#message');
const play = document.querySelector('#play');
let objectURL;
function populate() {
  const previous = segment.selectedOptions[0]?.text;
  segment.replaceChildren();
  for (const { dataset } of document.querySelectorAll('[data-camera]')) {
    if (dataset.camera !== camera.value) continue;
    const label = `Segment ${dataset.segment}`;
    const option = new Option(label, dataset.url, false, label === previous);
    option.dataset.number = dataset.segment;
    segment.add(option);
  }
}
async function loadVideo(url, file) {
  const response = await fetch(url);
  if (!response.ok || response.redirected) throw new Error('Segment unavailable. Refresh the route and check your login.');
  return remux(new Uint8Array(await response.arrayBuffer()), file === 'qcamera.ts');
}

async function watch() {
  if (play.disabled) return;
  play.disabled = segment.disabled = camera.disabled = true;
  video.pause();
  if (objectURL) URL.revokeObjectURL(objectURL);
  message.textContent = 'Preparing segment…';
  try {
    const blob = await loadVideo(segment.value, camera.value);
    video.dataset.segment = segment.selectedOptions[0].dataset.number;
    video.dataset.camera = camera.value;
    video.src = objectURL = URL.createObjectURL(blob);
    await video.play();
    message.textContent = segment.selectedOptions[0].text;
  } catch (error) {
    console.error(error);
    message.textContent = 'Cannot play segment. Check browser codec support or try another camera.';
  } finally {
    play.disabled = segment.disabled = camera.disabled = false;
  }
}
const form = document.querySelector('#clip');
const status = document.querySelector('#clipStatus');
const startSegment = form.querySelector('#StartSegment');
const endSegment = form.querySelector('#EndSegment');
const startTime = form.querySelector('#StartTime');
const endTime = form.querySelector('#EndTime');

function resetClip() {
  for (const select of [startSegment, endSegment]) {
    select.replaceChildren();
    for (const option of segment.options) select.add(new Option(option.text, option.dataset.number));
    select.selectedIndex = segment.selectedIndex;
  }
  startTime.value = '0';
  endTime.value = status.textContent = '';
}

for (const edge of ['Start', 'End']) {
  form.querySelector(`#mark${edge}`).onclick = () => {
    if (video.src !== objectURL || !video.readyState || play.disabled) {
      status.textContent = 'Play a segment first.';
      return;
    }
    form.querySelector(`#${edge}Segment`).selectedIndex = segment.selectedIndex;
    form.querySelector(`#${edge}Time`).value = video.currentTime.toFixed(6);
    status.textContent = `${edge} marked.`;
  };
}

// Intersect each decoded frame with the requested interval. Segment lengths
// vary, so advance the output clock by actual media time, not segment number.
async function appendSegment(source, blob, from, to, offset) {
  const input = new Input({ formats: [MP4], source: new BlobSource(blob) });
  try {
    const track = await input.getPrimaryVideoTrack();
    if (!track || !await track.canDecode()) throw new Error('Browser cannot decode this camera. Try qcamera.ts.');
    const duration = await track.computeDuration();
    const stop = to ?? duration;
    if (from >= stop || stop > duration + 0.000001) throw new Error(`Invalid range for a ${duration.toFixed(3)} second segment.`);
    const sink = new VideoSampleSink(track);
    let written = false;
    for await (const sample of sink.samples(0, stop)) {
      try {
        const begin = Math.max(from, sample.timestamp);
        const end = Math.min(stop, sample.timestamp + sample.duration);
        if (end - begin < 0.000001) continue;
        sample.setTimestamp(offset + (begin - from));
        sample.setDuration(end - begin);
        await source.add(sample);
        written = true;
      } finally {
        sample.close();
      }
    }
    if (!written) throw new Error('No frames in this time range.');
    return offset + (stop - from);
  } finally {
    input.dispose();
  }
}

async function exportClip() {
  const first = startSegment.selectedIndex;
  const last = endSegment.selectedIndex;
  const from = Number(startTime.value);
  const to = endTime.value === '' ? null : Number(endTime.value);
  if (first > last || (first === last && to !== null && from >= to)) throw new Error('End must be after start.');
  if (Number(endSegment.value) - Number(startSegment.value) !== last - first) {
    throw new Error('Missing segments. Request the missing footage and refresh the player.');
  }
  if (!window.VideoEncoder || !window.VideoDecoder) throw new Error('This browser does not support WebCodecs.');
  const file = camera.value;
  const output = new Output({ format: new Mp4OutputFormat(), target: new BufferTarget() });
  const source = new VideoSampleSource({ codec: 'avc', bitrate: 5_000_000 });
  output.addVideoTrack(source);
  await output.start();
  let offset = 0;
  try {
    for (let i = first; i <= last; i++) {
      if (i === last && to === 0) break;
      status.textContent = `Encoding ${segment.options[i].text} (${i - first + 1}/${last - first + 1})…`;
      const blob = await loadVideo(segment.options[i].value, file);
      offset = await appendSegment(source, blob, i === first ? from : 0, i === last ? to : null, offset);
    }
    await output.finalize();
  } catch (error) {
    await output.cancel();
    throw error;
  }
  const link = document.createElement('a');
  link.href = URL.createObjectURL(new Blob([output.target.buffer], { type: 'video/mp4' }));
  link.download = `${form.dataset.route}--${file}--${startSegment.value}-${from}--${endSegment.value}-${to ?? 'end'}.mp4`;
  link.click();
  setTimeout(() => URL.revokeObjectURL(link.href), 60000);
  status.textContent = `Clip ready · ${offset.toFixed(2)} seconds`;
}

form.onsubmit = async event => {
  event.preventDefault();
  if (play.disabled) return;
  video.pause();
  const controls = form.querySelector('fieldset');
  controls.disabled = play.disabled = segment.disabled = camera.disabled = true;
  try {
    await exportClip();
  } catch (error) {
    status.textContent = `Cannot export clip: ${error.message}`;
  } finally {
    controls.disabled = play.disabled = segment.disabled = camera.disabled = false;
  }
};

populate();
resetClip();
camera.onchange = () => {
  video.pause();
  delete video.dataset.segment;
  video.removeAttribute('src');
  video.load();
  populate();
  resetClip();
};
segment.onchange = play.onclick = watch;
video.onended = () => {
  if (segment.selectedIndex + 1 < segment.length) {
    segment.selectedIndex++;
    watch();
  }
};
