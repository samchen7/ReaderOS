/*
 * readeros-pdf: PDF rendering helper for ReaderOS.
 *
 * A small separate process around MuPDF. The UI talks to it over
 * stdin/stdout, so a damaged PDF can only crash this helper (which the UI
 * restarts) and the renderer's memory is returned to the system when a book
 * is closed.
 *
 * Protocol (one request, one reply; numbers are decimal ASCII):
 *
 *   open <n>\n<n bytes of path>     -> ok <pages>\n
 *   meta                            -> ok <n>\n<title>\n<author>\n   (n bytes)
 *   size <page>                     -> ok <width_pt*1000> <height_pt*1000>\n
 *   render <page> <width_px>        -> ok <w> <h> <n>\n<n bytes gray8, w*h>
 *   region <page> <width_px> <x> <y> <w> <h>
 *                                   -> ok <w> <h> <n>\n<n bytes gray8, w*h>
 *        the part (x, y, w, h) of the page as it would look when rendered
 *        <width_px> wide: an enlarged page is drawn one screen at a time and
 *        never needs more memory than that screen.
 *   text <page>                     -> ok <count> <n>\n<count records of 20 bytes>
 *        record: int32 codepoint, float32 x0, y0, x1, y1 (little endian,
 *        normalized 0..1 page coordinates); codepoint 10 marks a line end.
 *   close                           -> ok\n
 *   ping                            -> ok readeros-pdf <version>\n
 *   quit                            -> (process exits)
 *
 * Any failure is reported as "err <message>\n" and the helper keeps running.
 * Pages are 1-based.
 */
#include <mupdf/fitz.h>

#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

#define HELPER_VERSION "2"
#define MAX_PIXELS (16 * 1024 * 1024)
#define STORE_LIMIT (24 << 20)

static fz_context *ctx;
static fz_document *doc;
static int page_count;

static void reply_err(const char *msg)
{
	char clean[200];
	size_t i;
	for (i = 0; i + 1 < sizeof clean && msg[i]; i++)
		clean[i] = (msg[i] == '\n' || msg[i] == '\r') ? ' ' : msg[i];
	clean[i] = 0;
	printf("err %s\n", clean);
	fflush(stdout);
}

static void close_doc(void)
{
	if (doc)
	{
		fz_drop_document(ctx, doc);
		doc = NULL;
	}
	page_count = 0;
	fz_empty_store(ctx);
}

static int read_exact(char *buf, size_t n)
{
	size_t got = 0;
	while (got < n)
	{
		size_t r = fread(buf + got, 1, n - got, stdin);
		if (r == 0)
			return 0;
		got += r;
	}
	return 1;
}

static void cmd_open(long n)
{
	char *path;
	if (n <= 0 || n > 8192)
	{
		reply_err("bad path length");
		return;
	}
	path = malloc((size_t)n + 1);
	if (!path || !read_exact(path, (size_t)n))
	{
		free(path);
		reply_err("short read");
		return;
	}
	path[n] = 0;
	close_doc();
	fz_try(ctx)
	{
		doc = fz_open_document(ctx, path);
		if (fz_needs_password(ctx, doc))
			fz_throw(ctx, FZ_ERROR_ARGUMENT, "password protected");
		page_count = fz_count_pages(ctx, doc);
		if (page_count <= 0)
			fz_throw(ctx, FZ_ERROR_FORMAT, "no pages");
	}
	fz_catch(ctx)
	{
		char msg[200];
		snprintf(msg, sizeof msg, "%s", fz_caught_message(ctx));
		close_doc();
		free(path);
		reply_err(msg);
		return;
	}
	free(path);
	printf("ok %d\n", page_count);
	fflush(stdout);
}

static void cmd_meta(void)
{
	char title[512] = "", author[512] = "";
	char *p;
	if (!doc)
	{
		reply_err("no document");
		return;
	}
	fz_try(ctx)
	{
		fz_lookup_metadata(ctx, doc, FZ_META_INFO_TITLE, title, sizeof title);
		fz_lookup_metadata(ctx, doc, FZ_META_INFO_AUTHOR, author, sizeof author);
	}
	fz_catch(ctx)
	{
		title[0] = author[0] = 0;
	}
	for (p = title; *p; p++)
		if (*p == '\n' || *p == '\r')
			*p = ' ';
	for (p = author; *p; p++)
		if (*p == '\n' || *p == '\r')
			*p = ' ';
	printf("ok %zu\n%s\n%s\n", strlen(title) + strlen(author) + 2, title, author);
	fflush(stdout);
}

static int check_page(long page)
{
	if (!doc)
	{
		reply_err("no document");
		return 0;
	}
	if (page < 1 || page > page_count)
	{
		reply_err("page out of range");
		return 0;
	}
	return 1;
}

static void cmd_size(long page)
{
	fz_page *pg = NULL;
	fz_rect r = fz_empty_rect;
	int failed = 0;
	if (!check_page(page))
		return;
	fz_var(pg);
	fz_try(ctx)
	{
		pg = fz_load_page(ctx, doc, (int)page - 1);
		r = fz_bound_page(ctx, pg);
	}
	fz_always(ctx)
		fz_drop_page(ctx, pg);
	fz_catch(ctx)
		failed = 1;
	if (failed)
	{
		reply_err(fz_caught_message(ctx));
		return;
	}
	printf("ok %ld %ld\n", (long)((r.x1 - r.x0) * 1000 + 0.5f), (long)((r.y1 - r.y0) * 1000 + 0.5f));
	fflush(stdout);
}

static void cmd_render(long page, long width)
{
	fz_page *pg = NULL;
	fz_pixmap *pix = NULL;
	int failed = 0;
	if (!check_page(page))
		return;
	if (width < 16 || width > 8192)
	{
		reply_err("bad width");
		return;
	}
	fz_var(pg);
	fz_var(pix);
	fz_try(ctx)
	{
		fz_rect r;
		float scale;
		fz_matrix ctm;
		int w, h, y;
		ptrdiff_t stride;
		unsigned char *s;
		pg = fz_load_page(ctx, doc, (int)page - 1);
		r = fz_bound_page(ctx, pg);
		if (r.x1 - r.x0 <= 0 || r.y1 - r.y0 <= 0)
			fz_throw(ctx, FZ_ERROR_FORMAT, "empty page");
		scale = (float)width / (r.x1 - r.x0);
		if ((double)width * (double)((r.y1 - r.y0) * scale) > MAX_PIXELS)
			fz_throw(ctx, FZ_ERROR_LIMIT, "page too large");
		ctm = fz_scale(scale, scale);
		pix = fz_new_pixmap_from_page(ctx, pg, ctm, fz_device_gray(ctx), 0);
		w = fz_pixmap_width(ctx, pix);
		h = fz_pixmap_height(ctx, pix);
		stride = fz_pixmap_stride(ctx, pix);
		s = fz_pixmap_samples(ctx, pix);
		printf("ok %d %d %ld\n", w, h, (long)w * h);
		for (y = 0; y < h; y++)
			fwrite(s + (size_t)y * stride, 1, (size_t)w, stdout);
		fflush(stdout);
	}
	fz_always(ctx)
	{
		fz_drop_pixmap(ctx, pix);
		fz_drop_page(ctx, pg);
	}
	fz_catch(ctx)
		failed = 1;
	if (failed)
		reply_err(fz_caught_message(ctx));
}

static void cmd_region(long page, long width, long x, long y, long w, long h)
{
	fz_page *pg = NULL;
	fz_pixmap *pix = NULL;
	fz_device *dev = NULL;
	int failed = 0;
	if (!check_page(page))
		return;
	if (width < 16 || width > 65536)
	{
		reply_err("bad width");
		return;
	}
	if (x < 0 || y < 0 || w < 1 || h < 1 || w > 8192 || h > 8192 || (double)w * (double)h > MAX_PIXELS)
	{
		reply_err("bad region");
		return;
	}
	fz_var(pg);
	fz_var(pix);
	fz_var(dev);
	fz_try(ctx)
	{
		fz_rect r;
		float scale;
		fz_matrix ctm;
		fz_irect box;
		int row;
		ptrdiff_t stride;
		unsigned char *s;
		pg = fz_load_page(ctx, doc, (int)page - 1);
		r = fz_bound_page(ctx, pg);
		if (r.x1 - r.x0 <= 0 || r.y1 - r.y0 <= 0)
			fz_throw(ctx, FZ_ERROR_FORMAT, "empty page");
		scale = (float)width / (r.x1 - r.x0);
		if (x >= width || (double)y >= (double)(r.y1 - r.y0) * scale)
			fz_throw(ctx, FZ_ERROR_ARGUMENT, "region outside the page");
		/* the page's top-left corner is pixel (0, 0) */
		ctm = fz_pre_translate(fz_scale(scale, scale), -r.x0, -r.y0);
		box = fz_make_irect((int)x, (int)y, (int)(x + w), (int)(y + h));
		pix = fz_new_pixmap_with_bbox(ctx, fz_device_gray(ctx), box, NULL, 0);
		fz_clear_pixmap_with_value(ctx, pix, 255);
		dev = fz_new_draw_device(ctx, ctm, pix);
		fz_run_page(ctx, pg, dev, fz_identity, NULL);
		fz_close_device(ctx, dev);
		stride = fz_pixmap_stride(ctx, pix);
		s = fz_pixmap_samples(ctx, pix);
		printf("ok %ld %ld %ld\n", w, h, w * h);
		for (row = 0; row < h; row++)
			fwrite(s + (size_t)row * stride, 1, (size_t)w, stdout);
		fflush(stdout);
	}
	fz_always(ctx)
	{
		fz_drop_device(ctx, dev);
		fz_drop_pixmap(ctx, pix);
		fz_drop_page(ctx, pg);
	}
	fz_catch(ctx)
		failed = 1;
	if (failed)
		reply_err(fz_caught_message(ctx));
}

struct rec
{
	int32_t c;
	float x0, y0, x1, y1;
};

static void put_le32(unsigned char *out, uint32_t v)
{
	out[0] = v & 255;
	out[1] = (v >> 8) & 255;
	out[2] = (v >> 16) & 255;
	out[3] = (v >> 24) & 255;
}

static void put_rec(fz_buffer *buf, int32_t c, float x0, float y0, float x1, float y1)
{
	unsigned char out[20];
	float f[4];
	uint32_t u;
	int i;
	f[0] = x0;
	f[1] = y0;
	f[2] = x1;
	f[3] = y1;
	put_le32(out, (uint32_t)c);
	for (i = 0; i < 4; i++)
	{
		memcpy(&u, &f[i], 4);
		put_le32(out + 4 + i * 4, u);
	}
	fz_append_data(ctx, buf, out, sizeof out);
}

static void cmd_text(long page)
{
	fz_page *pg = NULL;
	fz_stext_page *st = NULL;
	fz_buffer *buf = NULL;
	int failed = 0;
	if (!check_page(page))
		return;
	fz_var(pg);
	fz_var(st);
	fz_var(buf);
	fz_try(ctx)
	{
		fz_stext_options opts;
		fz_stext_block *block;
		fz_rect r;
		float pw, ph;
		long count = 0;
		unsigned char *data;
		size_t len;
		memset(&opts, 0, sizeof opts);
		pg = fz_load_page(ctx, doc, (int)page - 1);
		r = fz_bound_page(ctx, pg);
		pw = r.x1 - r.x0;
		ph = r.y1 - r.y0;
		if (pw <= 0 || ph <= 0)
			fz_throw(ctx, FZ_ERROR_FORMAT, "empty page");
		st = fz_new_stext_page_from_page(ctx, pg, &opts);
		buf = fz_new_buffer(ctx, 4096);
		for (block = st->first_block; block; block = block->next)
		{
			fz_stext_line *line;
			if (block->type != FZ_STEXT_BLOCK_TEXT)
				continue;
			for (line = block->u.t.first_line; line; line = line->next)
			{
				fz_stext_char *ch;
				for (ch = line->first_char; ch; ch = ch->next)
				{
					fz_rect q = fz_rect_from_quad(ch->quad);
					put_rec(buf, ch->c, (q.x0 - r.x0) / pw, (q.y0 - r.y0) / ph, (q.x1 - r.x0) / pw, (q.y1 - r.y0) / ph);
					count++;
				}
				put_rec(buf, 10, 0, 0, 0, 0);
				count++;
			}
		}
		len = fz_buffer_storage(ctx, buf, &data);
		printf("ok %ld %zu\n", count, len);
		fwrite(data, 1, len, stdout);
		fflush(stdout);
	}
	fz_always(ctx)
	{
		fz_drop_buffer(ctx, buf);
		fz_drop_stext_page(ctx, st);
		fz_drop_page(ctx, pg);
	}
	fz_catch(ctx)
		failed = 1;
	if (failed)
		reply_err(fz_caught_message(ctx));
}

static void quiet(void *user, const char *message)
{
	(void)user;
	(void)message;
}

int main(int argc, char **argv)
{
	char line[256];
	if (argc > 1 && !strcmp(argv[1], "--version"))
	{
		printf("readeros-pdf %s (MuPDF %s)\n", HELPER_VERSION, FZ_VERSION);
		return 0;
	}
	ctx = fz_new_context(NULL, NULL, STORE_LIMIT);
	if (!ctx)
	{
		fprintf(stderr, "readeros-pdf: cannot create context\n");
		return 1;
	}
	fz_set_warning_callback(ctx, quiet, NULL);
	fz_set_error_callback(ctx, quiet, NULL);
	fz_try(ctx)
		fz_register_document_handlers(ctx);
	fz_catch(ctx)
	{
		fprintf(stderr, "readeros-pdf: cannot register handlers\n");
		return 1;
	}
	setvbuf(stdout, NULL, _IOFBF, 1 << 16);
	while (fgets(line, sizeof line, stdin))
	{
		char cmd[16] = "";
		long a = 0, b = 0, c = 0, d = 0, e = 0, f = 0;
		int n = sscanf(line, "%15s %ld %ld %ld %ld %ld %ld", cmd, &a, &b, &c, &d, &e, &f);
		if (n < 1)
			continue;
		if (!strcmp(cmd, "open") && n >= 2)
			cmd_open(a);
		else if (!strcmp(cmd, "meta"))
			cmd_meta();
		else if (!strcmp(cmd, "size") && n >= 2)
			cmd_size(a);
		else if (!strcmp(cmd, "render") && n >= 3)
			cmd_render(a, b);
		else if (!strcmp(cmd, "region") && n >= 7)
			cmd_region(a, b, c, d, e, f);
		else if (!strcmp(cmd, "text") && n >= 2)
			cmd_text(a);
		else if (!strcmp(cmd, "close"))
		{
			close_doc();
			printf("ok\n");
			fflush(stdout);
		}
		else if (!strcmp(cmd, "ping"))
		{
			printf("ok readeros-pdf %s\n", HELPER_VERSION);
			fflush(stdout);
		}
		else if (!strcmp(cmd, "quit"))
			break;
		else
			reply_err("unknown command");
	}
	close_doc();
	fz_drop_context(ctx);
	return 0;
}
