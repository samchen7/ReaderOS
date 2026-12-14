// Minimal PDF writer used only to generate test fixtures.
// Supports standard-14 Latin fonts, a non-embedded CJK font (STSong-Light),
// vector drawing and 8-bit grayscale images.
import zlib from 'node:zlib';

// Times-Roman advance widths (1/1000 em) for ASCII 32..126.
const TIMES = [
  250, 333, 408, 500, 500, 833, 778, 180, 333, 333, 500, 564, 250, 333, 250, 278, 500, 500, 500, 500, 500, 500, 500, 500, 500, 500, 278, 278,
  564, 564, 564, 444, 921, 722, 667, 667, 722, 611, 556, 722, 722, 333, 389, 722, 611, 889, 722, 722, 556, 722, 667, 556, 611, 722, 722, 944,
  722, 722, 611, 333, 278, 333, 469, 500, 333, 444, 500, 444, 500, 444, 333, 500, 500, 278, 278, 500, 278, 778, 500, 500, 500, 500, 333, 389,
  278, 500, 500, 722, 500, 500, 444, 480, 200, 480, 541,
];

export function timesWidth(text, size) {
  let w = 0;
  for (const ch of text) {
    const c = ch.charCodeAt(0);
    w += c >= 32 && c <= 126 ? TIMES[c - 32] : 500;
  }
  return (w * size) / 1000;
}

function pdfString(s) {
  return `(${String(s).replace(/\\/g, '\\\\').replace(/\(/g, '\\(').replace(/\)/g, '\\)')})`;
}

export function utf16Hex(s) {
  let hex = '';
  for (let i = 0; i < s.length; i += 1) hex += s.charCodeAt(i).toString(16).padStart(4, '0');
  return hex.toUpperCase();
}

function infoString(s) {
  // eslint-disable-next-line no-control-regex
  return /^[\x00-\x7f]*$/.test(s) ? pdfString(s) : `<FEFF${utf16Hex(s)}>`;
}

const n = (v) => (Math.round(v * 100) / 100).toString();

/** Content stream builder for one page. */
export class Canvas {
  constructor() {
    this.ops = [];
  }

  raw(op) {
    this.ops.push(op);
    return this;
  }

  text(font, size, x, y, str) {
    this.ops.push(`BT /${font} ${n(size)} Tf ${n(x)} ${n(y)} Td ${pdfString(str)} Tj ET`);
    return this;
  }

  cjk(size, x, y, str) {
    this.ops.push(`BT /FC ${n(size)} Tf ${n(x)} ${n(y)} Td <${utf16Hex(str)}> Tj ET`);
    return this;
  }

  line(x1, y1, x2, y2, width = 1) {
    this.ops.push(`${n(width)} w ${n(x1)} ${n(y1)} m ${n(x2)} ${n(y2)} l S`);
    return this;
  }

  rect(x, y, w, h, { fill = false, width = 1, gray = 0 } = {}) {
    if (fill) this.ops.push(`${n(gray)} g ${n(x)} ${n(y)} ${n(w)} ${n(h)} re f 0 g`);
    else this.ops.push(`${n(width)} w ${n(x)} ${n(y)} ${n(w)} ${n(h)} re S`);
    return this;
  }

  /** Ellipse rotated by `deg` around its centre. */
  ellipse(cx, cy, rx, ry, { fill = true, deg = 0, width = 1 } = {}) {
    const k = 0.5523;
    const rad = (deg * Math.PI) / 180;
    const cos = Math.cos(rad);
    const sin = Math.sin(rad);
    this.ops.push(`q ${n(cos)} ${n(sin)} ${n(-sin)} ${n(cos)} ${n(cx)} ${n(cy)} cm ${n(width)} w`);
    this.ops.push(
      `${n(rx)} 0 m ${n(rx)} ${n(ry * k)} ${n(rx * k)} ${n(ry)} 0 ${n(ry)} c ${n(-rx * k)} ${n(ry)} ${n(-rx)} ${n(ry * k)} ${n(-rx)} 0 c ` +
        `${n(-rx)} ${n(-ry * k)} ${n(-rx * k)} ${n(-ry)} 0 ${n(-ry)} c ${n(rx * k)} ${n(-ry)} ${n(rx)} ${n(-ry * k)} ${n(rx)} 0 c ${fill ? 'f' : 'S'}`,
    );
    this.ops.push('Q');
    return this;
  }

  curve(points, width = 1.2) {
    const [p0, ...rest] = points;
    let op = `${n(width)} w ${n(p0[0])} ${n(p0[1])} m`;
    for (let i = 0; i + 2 < rest.length + 0; i += 3) {
      op += ` ${n(rest[i][0])} ${n(rest[i][1])} ${n(rest[i + 1][0])} ${n(rest[i + 1][1])} ${n(rest[i + 2][0])} ${n(rest[i + 2][1])} c`;
    }
    this.ops.push(`${op} S`);
    return this;
  }

  image(name, x, y, w, h) {
    this.ops.push(`q ${n(w)} 0 0 ${n(h)} ${n(x)} ${n(y)} cm /${name} Do Q`);
    return this;
  }

  toString() {
    return this.ops.join('\n');
  }
}

export class PdfDocument {
  constructor({ title = '', author = '' } = {}) {
    this.title = title;
    this.author = author;
    this.pages = [];
  }

  /**
   * @param {number} width
   * @param {number} height
   * @param {Canvas} canvas
   * @param {{images?:Record<string,{width:number,height:number,gray:Buffer}>}} [res]
   */
  addPage(width, height, canvas, res = {}) {
    this.pages.push({ width, height, canvas, images: res.images || {} });
    return this;
  }

  build() {
    const objects = [];
    const add = (body) => {
      objects.push(body);
      return objects.length;
    };
    const stream = (dict, data) => {
      const z = zlib.deflateSync(data, { level: 9 });
      return Buffer.concat([Buffer.from(`<< ${dict} /Filter /FlateDecode /Length ${z.length} >>\nstream\n`, 'latin1'), z, Buffer.from('\nendstream', 'latin1')]);
    };

    const fonts = {
      F1: add('<< /Type /Font /Subtype /Type1 /BaseFont /Times-Roman /Encoding /WinAnsiEncoding >>'),
      F2: add('<< /Type /Font /Subtype /Type1 /BaseFont /Times-Bold /Encoding /WinAnsiEncoding >>'),
      F3: add('<< /Type /Font /Subtype /Type1 /BaseFont /Times-Italic /Encoding /WinAnsiEncoding >>'),
      F4: add('<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica /Encoding /WinAnsiEncoding >>'),
    };
    const desc = add(
      '<< /Type /FontDescriptor /FontName /STSong-Light /Flags 6 /FontBBox [-25 -254 1000 880] /ItalicAngle 0 /Ascent 880 /Descent -120 /CapHeight 880 /StemV 93 >>',
    );
    const cid = add(
      `<< /Type /Font /Subtype /CIDFontType0 /BaseFont /STSong-Light /CIDSystemInfo << /Registry (Adobe) /Ordering (GB1) /Supplement 4 >> /FontDescriptor ${desc} 0 R /DW 1000 >>`,
    );
    fonts.FC = add(`<< /Type /Font /Subtype /Type0 /BaseFont /STSong-Light /Encoding /UniGB-UCS2-H /DescendantFonts [${cid} 0 R] >>`);
    const fontDict = Object.entries(fonts)
      .map(([k, v]) => `/${k} ${v} 0 R`)
      .join(' ');

    const pagesNum = objects.length + 1;
    add('PAGES_PLACEHOLDER');
    const kids = [];
    for (const pg of this.pages) {
      const xobjs = [];
      for (const [name, img] of Object.entries(pg.images)) {
        const num = add(stream(`/Type /XObject /Subtype /Image /Width ${img.width} /Height ${img.height} /ColorSpace /DeviceGray /BitsPerComponent 8`, img.gray));
        xobjs.push(`/${name} ${num} 0 R`);
      }
      const content = add(stream('', Buffer.from(pg.canvas.toString(), 'latin1')));
      const resources = `<< /Font << ${fontDict} >>${xobjs.length ? ` /XObject << ${xobjs.join(' ')} >>` : ''} >>`;
      kids.push(
        add(`<< /Type /Page /Parent ${pagesNum} 0 R /MediaBox [0 0 ${n(pg.width)} ${n(pg.height)}] /Resources ${resources} /Contents ${content} 0 R >>`),
      );
    }
    objects[pagesNum - 1] = `<< /Type /Pages /Kids [${kids.map((k) => `${k} 0 R`).join(' ')}] /Count ${kids.length} >>`;
    const catalog = add(`<< /Type /Catalog /Pages ${pagesNum} 0 R >>`);
    const info = add(`<< /Title ${infoString(this.title)} /Author ${infoString(this.author)} /Producer (ReaderOS fixture generator) >>`);

    const chunks = [Buffer.from('%PDF-1.4\n%\xE2\xE3\xCF\xD3\n', 'latin1')];
    const offsets = [];
    let pos = chunks[0].length;
    objects.forEach((body, i) => {
      offsets.push(pos);
      const head = Buffer.from(`${i + 1} 0 obj\n`, 'latin1');
      const data = Buffer.isBuffer(body) ? body : Buffer.from(body, 'latin1');
      const tail = Buffer.from('\nendobj\n', 'latin1');
      chunks.push(head, data, tail);
      pos += head.length + data.length + tail.length;
    });
    let xref = `xref\n0 ${objects.length + 1}\n0000000000 65535 f \n`;
    for (const off of offsets) xref += `${String(off).padStart(10, '0')} 00000 n \n`;
    xref += `trailer\n<< /Size ${objects.length + 1} /Root ${catalog} 0 R /Info ${info} 0 R >>\nstartxref\n${pos}\n%%EOF\n`;
    chunks.push(Buffer.from(xref, 'latin1'));
    return Buffer.concat(chunks);
  }
}

/** Deterministic PRNG so fixtures are reproducible. */
export function mulberry32(seed) {
  let a = seed >>> 0;
  return () => {
    a |= 0;
    a = (a + 0x6d2b79f5) | 0;
    let t = Math.imul(a ^ (a >>> 15), 1 | a);
    t = (t + Math.imul(t ^ (t >>> 7), 61 | t)) ^ t;
    return ((t ^ (t >>> 14)) >>> 0) / 4294967296;
  };
}
