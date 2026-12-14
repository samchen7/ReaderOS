#!/usr/bin/env node
// Generates every PDF under fixtures/. Deterministic; safe to re-run.
//   node scripts/make-fixtures.mjs [--force]
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { execFileSync } from 'node:child_process';
import { fileURLToPath } from 'node:url';
import { Canvas, PdfDocument, timesWidth, mulberry32 } from './lib/pdf-writer.mjs';

const ROOT = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
const BOOKS = path.join(ROOT, 'fixtures', 'books');
const SAMPLES = path.join(ROOT, 'fixtures', 'import-samples');
const force = process.argv.includes('--force');

// ---------------------------------------------------------------------------
// Text content (original prose written for the fixtures)
// ---------------------------------------------------------------------------
const EN_CHAPTERS = [
  {
    title: 'The Lighthouse Keeper',
    paragraphs: [
      'The lighthouse stood at the end of a road that nobody had paved in forty years. Mara arrived on a Tuesday with one suitcase, a box of paper notebooks and a reading device that showed nothing but black letters on a pale grey page.',
      'She had been told that the lamp no longer needed a keeper. A small machine in the basement turned the light on at dusk and off at dawn, and it had done so without complaint since before she was born. What the harbour office wanted was a person who would write down what the machine could not see.',
      'So every evening she climbed the one hundred and twelve steps, opened the ledger and recorded the colour of the water, the direction of the gulls and the names of the boats that came home late. It was slow work, and she found that she liked slow work.',
      'On the first night a fog came in from the north. The beam of the lighthouse swept across it like a hand smoothing a bedsheet. Mara sat on the gallery with her device and read until the battery icon was the only thing that reminded her of time.',
    ],
  },
  {
    title: 'A Ledger of Small Things',
    paragraphs: [
      'The previous keeper had left a shelf of ledgers bound in green cloth. Each page was ruled by hand. In the margins he had drawn tiny semaphore flags to mark the days when the supply boat was late.',
      'Mara copied his habit. She drew a flag for the late boat, a circle for a clear sky and a short wavy line for rain. After a month the margins looked like a quiet kind of music, and she could read a whole week at a glance.',
      'She began to underline sentences in the books she read as well. Not many, perhaps one on every tenth page. A sentence had to earn its line. When she pressed her finger on the glass and dragged it across the words, the page answered with a soft grey band, and that was enough.',
      'The harbour master visited in March. He looked at the ledgers, then at the device on the table, and asked which one she trusted more. She said that she trusted the one she had written in most recently, and he laughed and stayed for tea.',
    ],
  },
  {
    title: 'The Cartographer Arrives',
    paragraphs: [
      'In April a cartographer came to redraw the coast. He carried brass instruments in a leather case and a roll of paper longer than the kitchen table. His name was Ilan, and he spoke as if every sentence had been measured twice.',
      'He explained that the old charts were wrong by the width of a fishing boat. That did not sound like much, he said, until you were the fishing boat. Mara offered him the spare room and the use of the gallery, where the wind was steady and the light was honest.',
      'For two weeks they worked side by side without speaking much. He measured angles to the far headland. She wrote down the tide. In the evening they compared numbers, and when the numbers disagreed they walked down to the rocks and looked for themselves.',
      'The cartographer kept his own notes in pencil and never erased anything. A wrong line, he said, is still a record of where you were standing when you drew it. Mara wrote that sentence in the ledger and drew a small flag beside it.',
    ],
  },
  {
    title: 'What the Machine Could Not See',
    paragraphs: [
      'The machine in the basement counted hours of lamp light, revolutions of the lens and litres of fuel. It did not count the seals that slept on the lower steps, or the night a boy from the village rowed out alone and had to be shouted home.',
      'Mara thought about this often. A record is only as wide as the questions that were asked when it was designed. The ledger was narrow too, but it could be widened with a pencil, and the machine could not.',
      'By midsummer the new chart was finished. Ilan pinned it to the wall and they stood back. The coast looked the same as it always had, only now the paper agreed with it. He packed the brass instruments, shook her hand and left a spare pencil on the windowsill.',
      'That night she read until the page count at the bottom of the screen said she had reached the end. She closed the cover, climbed the steps one more time and wrote a single line in the ledger: clear sky, calm water, nothing to report, everything worth remembering.',
    ],
  },
];

const TIDES_CHAPTERS = [
  {
    title: 'Field Notes on Tides',
    paragraphs: [
      'A tide table is a promise made by arithmetic. It tells you when the water will arrive long before the water knows it is coming, and it is right so often that sailors forget it is only a prediction.',
      'These notes were collected over one winter on a shingle beach. They describe the spring tides, the neap tides and the stubborn afternoons when the estuary refused to follow the table at all.',
      'The first lesson is patience. Stand on the same rock at the same hour for a fortnight and the pattern appears by itself. The second lesson is humility, which arrives on the first day the wind decides the matter instead.',
      'Bring a notebook, a pencil that works in the rain and a watch you do not mind getting wet. Write the time first, then the height, then anything strange. The strange things turn out to be the useful ones.',
    ],
  },
  {
    title: 'The Estuary',
    paragraphs: [
      'Where the river meets the sea the tide runs late. Fresh water rides on top of salt water and the two argue for an hour before either gives way. A marker post in the channel shows the argument plainly: weed pointing upstream at the foot, driftwood heading downstream at the top.',
      'An estuary rewards people who return. Nothing about it can be understood in a single visit, and nearly everything can be understood in twenty.',
    ],
  },
];

const ALMANAC = [
  {
    title: 'The Old Almanac',
    paragraphs: [
      'This volume was reproduced from a library copy. The paper had yellowed and several corners were folded, and the camera recorded all of it faithfully.',
      'January: frost on eleven mornings. The well froze twice. The carrier brought salt, lamp oil and a parcel of seed catalogues which were read aloud in the kitchen.',
      'February: snow lay for nine days. The mill wheel was mended. A fox was seen at noon by the lower gate, which the old people took for a sign of a late spring.',
      'March: ploughing began on the south field. Rooks returned to the elms. The river ran high and brown after the thaw and carried away the footbridge rail.',
    ],
  },
  {
    title: 'Spring Quarter',
    paragraphs: [
      'April: swallows on the fourteenth. Potatoes set in the long ridge. Rain on most afternoons, light and warm, and the lane was mud to the ankle.',
      'May: the orchard in blossom for a full fortnight. Bees worked from first light. Shearing was put back a week on account of cold nights.',
      'June: hay cut in the meadow, three days of sun, carried dry. The longest day was marked with a supper in the yard and a fiddle from the next parish.',
      'These entries were written in ink at the kitchen table. Where the hand is unclear the scan has been left as it is, since guessing would be worse than a gap.',
    ],
  },
];

const ZH_CHAPTERS = [
  {
    title: '纸上的光',
    paragraphs: [
      '很多年以后，我仍然记得第一次在电子墨水屏上读完一本书的那个下午。窗外下着小雨，屏幕上的字安静得像是印上去的，翻页的时候，整个页面轻轻闪了一下，然后一切又回到静止。',
      '那块屏幕不会发光。它只是反射房间里已有的光线，像一张真正的纸那样。傍晚光线暗下来的时候，我才打开前光，淡淡的一层，刚好够看清每一个字。',
      '朋友问我，为什么不用更快更亮的平板。我想了很久，回答说，因为它慢。慢的东西让人愿意停下来，愿意把一段话读两遍，愿意在旁边写下一行自己的想法。',
      '后来我才明白，阅读真正需要的东西很少：一页清楚的文字，一个不会打扰你的界面，还有一段属于自己的时间。',
    ],
  },
  {
    title: '慢的好处',
    paragraphs: [
      '电子墨水屏的刷新很慢，这是它最常被人抱怨的地方。可是换一个角度想，正因为每一次刷新都有代价，界面才不得不变得克制：没有滚动的广告，没有跳动的提示，也没有需要不断下拉的信息流。',
      '一个为这种屏幕设计的系统，必须学会只更新真正发生变化的那一小块区域。翻页的时候更新正文，调节亮度的时候只更新那一根细细的进度条。其余的部分，就让它安安静静地留在那里。',
      '这种克制是一种礼貌。它假设读者的注意力是珍贵的，不应该被随意打断。',
      '我在书页的空白处写过一句话：好的工具会在你需要它的时候出现，在你不需要它的时候消失。写完之后，我给这句话画了一条线，又在旁边加了一个书签。',
    ],
  },
  {
    title: '笔记与书签',
    paragraphs: [
      '我有一个习惯，读到喜欢的句子就把它标出来。时间久了，这些被标出来的句子连在一起，变成了另一本很薄的书，只属于我一个人。',
      '有些书是扫描的旧版本，没有可以选择的文字。遇到这样的书，我就直接在页面上写字，像在纸上那样。笔迹不会改动原来的书，它只是浮在上面的一层，随时可以擦掉。',
      '书签则是另一种记号。它不解释什么，只是告诉将来的自己：这里值得再回来一次。',
      '把笔记导出来的那一天，我把它们按照书名和页码排好，存成一个很小的文本文件。它比任何一张照片都更像是那一年的我。',
    ],
  },
  {
    title: '琴谱也是书',
    paragraphs: [
      '家里的钢琴旁边一直放着一叠琴谱。纸张太大，翻页的时候总要停下手来，一首曲子常常在最要紧的地方被打断。',
      '后来我把琴谱也放进了阅读器，把屏幕横过来，一页谱子分成上中下三段来看。相邻的两段之间留着一部分重叠，这样一个小节即使被切开，在下一段里也能完整地再看到一次。',
      '练琴的时候，我会记下今天练到了第几小节，练了几遍，哪里还不够稳。这些记录和读书的笔记放在一起，没有什么不同。',
      '说到底，琴谱也是一种书，只不过它要用手来读。',
    ],
  },
];

// ---------------------------------------------------------------------------
// Book layout
// ---------------------------------------------------------------------------
function wrapLatin(text, size, maxWidth) {
  const words = text.split(/\s+/);
  const lines = [];
  let line = '';
  for (const w of words) {
    const cand = line ? `${line} ${w}` : w;
    if (timesWidth(cand, size) > maxWidth && line) {
      lines.push(line);
      line = w;
    } else line = cand;
  }
  if (line) lines.push(line);
  return lines;
}

const NO_LINE_START = '，。、；：？！”’）》';

function wrapCjk(text, perLine) {
  const lines = [];
  let line = '';
  for (const ch of text) {
    if (line.length >= perLine && !NO_LINE_START.includes(ch)) {
      lines.push(line);
      line = '';
    }
    line += ch;
  }
  if (line) lines.push(line);
  return lines;
}

function buildTextBook({ title, author, chapters, cjk = false, repeat = 1, pageW = 420, pageH = 595 }) {
  const doc = new PdfDocument({ title, author });
  const margin = { left: 46, right: 46, top: 58, bottom: 56 };
  const size = cjk ? 13 : 12.5;
  const leading = cjk ? 23 : 18.5;
  const width = pageW - margin.left - margin.right;
  let canvas = null;
  let y = 0;
  let pageNo = 0;

  const footer = () => {
    const label = `- ${pageNo} -`;
    canvas.text('F4', 9, pageW / 2 - label.length * 2.2, 30, label);
  };
  const newPage = () => {
    if (canvas) {
      footer();
      doc.addPage(pageW, pageH, canvas);
    }
    canvas = new Canvas();
    pageNo += 1;
    y = pageH - margin.top;
  };

  // Title page
  newPage();
  if (cjk) {
    canvas.cjk(30, margin.left, pageH - 210, title);
    canvas.cjk(15, margin.left, pageH - 250, author);
  } else {
    wrapLatin(title, 28, width).forEach((ln, i) => canvas.text('F2', 28, margin.left, pageH - 200 - i * 34, ln));
    canvas.text('F3', 15, margin.left, pageH - 290, author);
  }
  canvas.line(margin.left, pageH - 310, margin.left + 120, pageH - 310, 1.5);

  let chapterNo = 0;
  for (let r = 0; r < repeat; r += 1) {
    for (const ch of chapters) {
      chapterNo += 1;
      newPage();
      y -= 40;
      if (cjk) canvas.cjk(21, margin.left, y, ch.title);
      else {
        canvas.text('F4', 10, margin.left, y + 30, `CHAPTER ${chapterNo}`);
        canvas.text('F2', 21, margin.left, y, ch.title);
      }
      y -= 44;
      for (const para of ch.paragraphs) {
        const lines = cjk ? wrapCjk(`　　${para}`, Math.floor(width / size)) : wrapLatin(para, size, width);
        for (const ln of lines) {
          if (y < margin.bottom) newPage();
          if (cjk) canvas.cjk(size, margin.left, y, ln);
          else canvas.text('F1', size, margin.left, y, ln);
          y -= leading;
        }
        y -= leading * 0.55;
      }
    }
  }
  footer();
  doc.addPage(pageW, pageH, canvas);
  return doc.build();
}

// ---------------------------------------------------------------------------
// Scanned (image-only) book
// ---------------------------------------------------------------------------
function readPgm(file) {
  const buf = fs.readFileSync(file);
  let pos = 0;
  const token = () => {
    while (buf[pos] === 0x23 || buf[pos] <= 0x20) {
      if (buf[pos] === 0x23) while (buf[pos] !== 0x0a) pos += 1;
      pos += 1;
    }
    let s = '';
    while (buf[pos] > 0x20) {
      s += String.fromCharCode(buf[pos]);
      pos += 1;
    }
    return s;
  };
  if (token() !== 'P5') throw new Error('not a binary PGM');
  const width = Number(token());
  const height = Number(token());
  token();
  pos += 1;
  return { width, height, gray: Buffer.from(buf.subarray(pos, pos + width * height)) };
}

function ageScan(img, rand) {
  const { width, height, gray } = img;
  for (let yy = 0; yy < height; yy += 1) {
    for (let xx = 0; xx < width; xx += 1) {
      const i = yy * width + xx;
      // Paper tone, soft vignette towards the binding edge and sensor noise.
      const edge = Math.min(xx, width - xx) / width;
      const shade = edge < 0.06 ? (0.06 - edge) * 420 : 0;
      let v = Math.min(gray[i], 236) - shade + (rand() - 0.5) * 16;
      if (rand() < 0.00035) v -= 120; // dust
      gray[i] = Math.max(0, Math.min(255, Math.round(v)));
    }
  }
  return img;
}

function syntheticScanPage(width, height, rand) {
  // Fallback when no rasterizer is installed: word-like bars on grey paper.
  const gray = Buffer.alloc(width * height, 232);
  let yy = 150;
  while (yy < height - 150) {
    let xx = 90;
    const lineEnd = width - 90 - (rand() < 0.2 ? 250 * rand() : 0);
    while (xx < lineEnd) {
      const w = 18 + Math.floor(rand() * 70);
      for (let dy = 0; dy < 11; dy += 1) for (let dx = 0; dx < w && xx + dx < lineEnd; dx += 1) gray[(yy + dy) * width + xx + dx] = 40 + Math.floor(rand() * 50);
      xx += w + 12;
    }
    yy += 30;
  }
  return { width, height, gray };
}

function buildScannedBook({ title, author }) {
  const source = buildTextBook({ title, author, chapters: ALMANAC, repeat: 1 });
  const tmp = fs.mkdtempSync(path.join(os.tmpdir(), 'readeros-scan-'));
  const rand = mulberry32(20240607);
  let images = [];
  try {
    fs.writeFileSync(path.join(tmp, 'src.pdf'), source);
    execFileSync('pdftoppm', ['-gray', '-r', '140', path.join(tmp, 'src.pdf'), path.join(tmp, 'pg')], { stdio: 'ignore' });
    images = fs
      .readdirSync(tmp)
      .filter((f) => f.endsWith('.pgm'))
      .sort()
      .map((f) => ageScan(readPgm(path.join(tmp, f)), rand));
  } catch {
    console.warn('  pdftoppm not available, using synthetic scan pages');
    images = [0, 1, 2, 3].map(() => ageScan(syntheticScanPage(817, 1157, rand), rand));
  } finally {
    fs.rmSync(tmp, { recursive: true, force: true });
  }
  const doc = new PdfDocument({ title, author });
  for (const img of images) {
    const c = new Canvas();
    c.image('Im0', 0, 0, 420, 595);
    doc.addPage(420, 595, c, { images: { Im0: img } });
  }
  return doc.build();
}

// ---------------------------------------------------------------------------
// Piano score
// ---------------------------------------------------------------------------
function drawTrebleClef(c, x, yBottomLine, sp) {
  const y = yBottomLine;
  c.curve(
    [
      [x + 5, y - sp * 1.2],
      [x + 1, y - sp * 1.6], [x - 2, y - sp * 0.4], [x + 4, y + sp * 0.2],
      [x + 12, y + sp * 1.0], [x + 13, y + sp * 2.6], [x + 5, y + sp * 2.6],
      [x - 3, y + sp * 2.6], [x - 3, y + sp * 1.0], [x + 5, y + sp * 1.0],
      [x + 10, y + sp * 1.0], [x + 10, y + sp * 2.0], [x + 5, y + sp * 1.9],
    ],
    1.6,
  );
  c.curve(
    [
      [x + 4, y + sp * 0.2],
      [x + 1, y + sp * 2.5], [x + 3, y + sp * 5.2], [x + 8, y + sp * 5.6],
      [x + 12, y + sp * 5.0], [x + 9, y + sp * 3.6], [x + 5, y + sp * 2.6],
    ],
    1.6,
  );
  c.line(x + 5.5, y + sp * 5.4, x + 5.5, y - sp * 1.2, 1.4);
}

function drawBassClef(c, x, yBottomLine, sp) {
  const y = yBottomLine;
  c.ellipse(x + 2, y + sp * 3, 2.2, 2.2);
  c.curve(
    [
      [x + 2, y + sp * 3],
      [x + 2, y + sp * 4.4], [x + 13, y + sp * 4.6], [x + 13, y + sp * 2.8],
      [x + 13, y + sp * 1.4], [x + 6, y + sp * 0.4], [x, y + sp * 0.1],
    ],
    2,
  );
  c.ellipse(x + 17, y + sp * 3.5, 1.3, 1.3);
  c.ellipse(x + 17, y + sp * 2.5, 1.3, 1.3);
}

function drawNote(c, x, y, { sp, hollow = false, stemUp = true, stem = true, yStaffBottom, pos }) {
  c.ellipse(x, y, sp * 0.62, sp * 0.44, { fill: !hollow, deg: 20, width: 1.3 });
  if (stem) {
    const sx = stemUp ? x + sp * 0.56 : x - sp * 0.56;
    c.line(sx, y, sx, stemUp ? y + sp * 3.3 : y - sp * 3.3, 1);
  }
  // Ledger lines below / above the staff.
  for (let p = -2; p >= pos; p -= 2) c.line(x - sp, yStaffBottom + (p * sp) / 2, x + sp, yStaffBottom + (p * sp) / 2, 0.9);
  for (let p = 10; p <= pos; p += 2) c.line(x - sp, yStaffBottom + (p * sp) / 2, x + sp, yStaffBottom + (p * sp) / 2, 0.9);
}

function buildScore({ title, subtitle, composer, pageW, pageH, pages, seed, cjkTitle = false }) {
  const doc = new PdfDocument({ title, author: composer });
  const rand = mulberry32(seed);
  const sp = 6.2; // staff space
  const left = 54;
  const right = pageW - 44;
  const staffH = sp * 4;
  const staffGap = 46;
  const systemH = staffH * 2 + staffGap;
  let measure = 1;

  for (let p = 0; p < pages; p += 1) {
    const c = new Canvas();
    let top = pageH - 62;
    if (p === 0) {
      if (cjkTitle) c.cjk(24, pageW / 2 - title.length * 12, pageH - 70, title);
      else c.text('F2', 24, pageW / 2 - timesWidth(title, 24) / 2, pageH - 70, title);
      c.text('F3', 12, pageW / 2 - timesWidth(subtitle, 12) / 2, pageH - 90, subtitle);
      c.text('F1', 11, right - timesWidth(composer, 11), pageH - 112, composer);
      top = pageH - 150;
    } else {
      c.text('F3', 9.5, left, pageH - 40, title.match(/^[\x20-\x7e]+$/) ? title : subtitle);
      c.text('F1', 9.5, right - 12, pageH - 40, String(p + 1));
    }
    const available = top - 56;
    const systems = Math.max(4, Math.floor(available / (systemH + 44)));
    const pitch = available / systems;
    const lastPage = p === pages - 1;

    for (let s = 0; s < systems; s += 1) {
      const trebleBottom = top - s * pitch - staffH;
      const bassBottom = trebleBottom - staffGap - staffH;
      for (let i = 0; i < 5; i += 1) {
        c.line(left, trebleBottom + i * sp, right, trebleBottom + i * sp, 0.7);
        c.line(left, bassBottom + i * sp, right, bassBottom + i * sp, 0.7);
      }
      // System bracket and opening barline.
      c.line(left, bassBottom, left, trebleBottom + staffH, 1.2);
      c.line(left - 5, bassBottom - 1, left - 5, trebleBottom + staffH + 1, 2.6);
      drawTrebleClef(c, left + 7, trebleBottom, sp);
      drawBassClef(c, left + 7, bassBottom, sp);
      let x0 = left + 34;
      if (s === 0 && p === 0) {
        for (const yb of [trebleBottom, bassBottom]) {
          c.text('F2', 15, x0, yb + sp * 2 + 0.5, '4');
          c.text('F2', 15, x0, yb + 0.5, '4');
        }
        x0 += 18;
      }
      c.text('F4', 8, left + 2, trebleBottom + staffH + 9, String(measure));
      if ((measure - 1) % 8 === 0) c.text('F3', 11, x0 + 4, trebleBottom - 20, ['p', 'mf', 'f', 'mp'][Math.floor(rand() * 4)]);

      const measures = 4;
      const mw = (right - x0) / measures;
      let pos = 4 + Math.floor(rand() * 4);
      for (let m = 0; m < measures; m += 1) {
        const mx = x0 + m * mw;
        const eighths = rand() < 0.45;
        const count = eighths ? 8 : 4;
        const stepX = (mw - 16) / count;
        const beamPts = [];
        for (let k = 0; k < count; k += 1) {
          pos += Math.floor(rand() * 5) - 2;
          pos = Math.max(-2, Math.min(11, pos));
          const nx = mx + 12 + k * stepX;
          const ny = trebleBottom + (pos * sp) / 2;
          const stemUp = pos < 4;
          drawNote(c, nx, ny, { sp, stemUp, yStaffBottom: trebleBottom, pos });
          if (eighths) {
            beamPts.push([stemUp ? nx + sp * 0.56 : nx - sp * 0.56, stemUp ? ny + sp * 3.3 : ny - sp * 3.3]);
            if (beamPts.length === 2) {
              c.line(beamPts[0][0], beamPts[0][1], beamPts[1][0], beamPts[1][1], 2.6);
              beamPts.length = 0;
            }
          }
        }
        // Left hand: two half-note chords per bar.
        for (let k = 0; k < 2; k += 1) {
          const bp = Math.floor(rand() * 6);
          const nx = mx + 12 + k * (mw / 2);
          drawNote(c, nx, bassBottom + (bp * sp) / 2, { sp, hollow: true, stemUp: true, yStaffBottom: bassBottom, pos: bp });
          drawNote(c, nx, bassBottom + ((bp + 4) * sp) / 2, { sp, hollow: true, stem: false, yStaffBottom: bassBottom, pos: bp + 4 });
        }
        const bx = mx + mw;
        const finalBar = lastPage && s === systems - 1 && m === measures - 1;
        if (finalBar) {
          c.line(bx - 4, bassBottom, bx - 4, trebleBottom + staffH, 0.9);
          c.line(bx - 1, bassBottom, bx - 1, trebleBottom + staffH, 2.8);
        } else {
          c.line(bx, bassBottom, bx, trebleBottom + staffH, 0.9);
        }
        measure += 1;
      }
    }
    doc.addPage(pageW, pageH, c);
  }
  return doc.build();
}

// ---------------------------------------------------------------------------
function write(dir, name, bytes) {
  fs.mkdirSync(dir, { recursive: true });
  const file = path.join(dir, name);
  if (fs.existsSync(file) && !force) {
    console.log(`  keep   ${path.relative(ROOT, file)}`);
    return;
  }
  fs.writeFileSync(file, bytes);
  console.log(`  write  ${path.relative(ROOT, file)} (${Math.round(bytes.length / 1024)} KB)`);
}

console.log('Generating fixtures');
write(BOOKS, '纸上的光 - 林默.pdf', buildTextBook({ title: '纸上的光', author: '林默', chapters: ZH_CHAPTERS, cjk: true, repeat: 1 }));
write(BOOKS, 'The Lighthouse Ledger - Mara Quill.pdf', buildTextBook({ title: 'The Lighthouse Ledger', author: 'Mara Quill', chapters: EN_CHAPTERS, repeat: 3 }));
write(BOOKS, '旧年历（影印版）.pdf', buildScannedBook({ title: 'The Old Almanac', author: 'Anonymous' }));
write(
  BOOKS,
  '钢琴谱 - C大调练习曲.pdf',
  buildScore({ title: 'C大调练习曲', subtitle: 'Etude in C major', composer: 'ReaderOS Fixtures', pageW: 595.28, pageH: 841.89, pages: 3, seed: 11, cjkTitle: true }),
);
write(
  BOOKS,
  'Sonatina in G - Piano Score.pdf',
  buildScore({ title: 'Sonatina in G', subtitle: 'Allegretto', composer: 'ReaderOS Fixtures', pageW: 612, pageH: 792, pages: 2, seed: 29 }),
);

write(SAMPLES, 'Field Notes on Tides - R. Marsh.pdf', buildTextBook({ title: 'Field Notes on Tides', author: 'R. Marsh', chapters: TIDES_CHAPTERS, repeat: 1 }));
write(
  SAMPLES,
  '夜曲 Nocturne Op.9.pdf',
  buildScore({ title: 'Nocturne', subtitle: 'Op. 9 (fixture)', composer: 'ReaderOS Fixtures', pageW: 595.28, pageH: 841.89, pages: 2, seed: 47 }),
);
write(SAMPLES, 'Untitled Manuscript.pdf', buildTextBook({ title: 'Untitled Manuscript', author: '', chapters: [TIDES_CHAPTERS[1]], repeat: 1 }));
// Files the scanner must ignore or reject.
write(SAMPLES, '._纸上的光 - 林默.pdf', Buffer.from('\x00\x05\x16\x07\x00\x02\x00\x00Mac OS X        ', 'latin1'));
write(SAMPLES, '下载中.pdf.part', Buffer.from('%PDF-1.4\npartial download', 'latin1'));
write(SAMPLES, 'broken.pdf', Buffer.from('%PDF-1.4\nthis file is intentionally corrupt\n%%EOF\n', 'latin1'));
write(SAMPLES, 'not-a-pdf.pdf', Buffer.from('plain text pretending to be a pdf\n', 'latin1'));

const wifiFile = path.join(ROOT, 'fixtures', 'hardware', 'wifi-networks.json');
if (!fs.existsSync(wifiFile) || force) {
  fs.mkdirSync(path.dirname(wifiFile), { recursive: true });
  fs.writeFileSync(
    wifiFile,
    `${JSON.stringify(
      [
        { ssid: 'ReaderLab-5G', signal: 86, secured: true, password: 'paperwhite' },
        { ssid: 'Study Room', signal: 71, secured: true, password: 'quiet-pages-42' },
        { ssid: 'Library Guest', signal: 58, secured: false },
        { ssid: '钢琴教室', signal: 44, secured: true, password: 'andante88' },
        { ssid: 'Neighbour_2.4G', signal: 23, secured: true, password: 'do-not-use-000' },
      ],
      null,
      2,
    )}\n`,
  );
  console.log('  write  fixtures/hardware/wifi-networks.json');
}
console.log('Done');
