import { Input, BufferSource, MPEG_TS, EncodedPacketSink, EncodedPacket, Output,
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
    segment.add(new Option(label, dataset.url, false, label === previous));
  }
}
async function watch() {
  if (play.disabled) return;
  play.disabled = segment.disabled = camera.disabled = true;
  video.pause();
  if (objectURL) URL.revokeObjectURL(objectURL);
  message.textContent = 'Preparing segment…';
  try {
    const response = await fetch(segment.value);
    if (!response.ok) throw new Error('Segment unavailable');
    const blob = await remux(new Uint8Array(await response.arrayBuffer()), camera.value === 'qcamera.ts');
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
populate();
camera.onchange = () => { video.pause(); populate(); };
segment.onchange = play.onclick = watch;
video.onended = () => {
  if (segment.selectedIndex + 1 < segment.length) {
    segment.selectedIndex++;
    watch();
  }
};
