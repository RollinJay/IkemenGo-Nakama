package main

// The WebM writer behind videoRecordStart: VP8 video (libvpx) and Opus audio
// (FFmpeg's own encoder, or libopus where a system FFmpeg has it), muxed by
// FFmpeg's webm muxer. All calls on one webmWriter come from one goroutine
// (videoRecorder.run).

/*
#cgo pkg-config: libavformat libavcodec libavutil libswscale libswresample
#include <stdlib.h>
#include <string.h>
#include <libavformat/avformat.h>
#include <libavcodec/avcodec.h>
#include <libavutil/audio_fifo.h>
#include <libavutil/channel_layout.h>
#include <libavutil/imgutils.h>
#include <libavutil/opt.h>
#include <libswscale/swscale.h>
#include <libswresample/swresample.h>

#pragma GCC diagnostic ignored "-Wdeprecated-declarations"

typedef struct {
	AVFormatContext *fmt;
	AVCodecContext *venc;
	AVCodecContext *aenc;
	AVStream *vst;
	AVStream *ast;
	struct SwsContext *sws;
	int swsW, swsH, swsFmt;
	SwrContext *swr;
	AVAudioFifo *fifo;
	AVFrame *vframe;
	AVFrame *aframe;
	AVPacket *pkt;
	int64_t vpts;
	int64_t apts;
	int srcRate;
	int headerWritten;
	char err[256];
} ikvrec;

static void ikvrec_seterr(ikvrec *r, const char *what, int code) {
	char buf[128] = {0};
	if (code < 0) {
		av_strerror(code, buf, sizeof(buf));
	}
	snprintf(r->err, sizeof(r->err), "%s%s%s", what, buf[0] ? ": " : "", buf);
}

static int ikvrec_drain(ikvrec *r, AVCodecContext *enc, AVStream *st) {
	for (;;) {
		int ret = avcodec_receive_packet(enc, r->pkt);
		if (ret == AVERROR(EAGAIN) || ret == AVERROR_EOF) {
			return 0;
		}
		if (ret < 0) {
			ikvrec_seterr(r, "encode", ret);
			return ret;
		}
		av_packet_rescale_ts(r->pkt, enc->time_base, st->time_base);
		r->pkt->stream_index = st->index;
		ret = av_interleaved_write_frame(r->fmt, r->pkt);
		if (ret < 0) {
			ikvrec_seterr(r, "write", ret);
			return ret;
		}
	}
}

static enum AVSampleFormat ikvrec_samplefmt(const AVCodec *c) {
	const enum AVSampleFormat want[] = {AV_SAMPLE_FMT_FLTP, AV_SAMPLE_FMT_FLT, AV_SAMPLE_FMT_S16};
	if (c->sample_fmts == NULL) {
		return AV_SAMPLE_FMT_FLTP;
	}
	for (int i = 0; i < 3; i++) {
		for (const enum AVSampleFormat *f = c->sample_fmts; *f != AV_SAMPLE_FMT_NONE; f++) {
			if (*f == want[i]) {
				return *f;
			}
		}
	}
	return c->sample_fmts[0];
}

static int ikvrec_samplerate(const AVCodec *c, int src) {
	if (c->supported_samplerates == NULL) {
		return src;
	}
	for (const int *p = c->supported_samplerates; *p != 0; p++) {
		if (*p == src) {
			return src;
		}
	}
	for (const int *p = c->supported_samplerates; *p != 0; p++) {
		if (*p == 48000) {
			return 48000;
		}
	}
	return c->supported_samplerates[0];
}

// Opens path for writing. srcRate 0: no audio track.
static ikvrec *ikvrec_open(const char *path, int w, int h, int fps, int vbitrate, int crf,
	int threads, int cpuUsed, int srcRate, int abitrate, char *errOut, int errLen) {
	ikvrec *r = calloc(1, sizeof(ikvrec));
	if (r == NULL) {
		snprintf(errOut, errLen, "out of memory");
		return NULL;
	}
	int ret = avformat_alloc_output_context2(&r->fmt, NULL, "webm", path);
	if (ret < 0 || r->fmt == NULL) {
		ikvrec_seterr(r, "no webm muxer", ret);
		goto fail;
	}
	r->pkt = av_packet_alloc();

	// Video: VP8.
	const AVCodec *vc = avcodec_find_encoder_by_name("libvpx");
	if (vc == NULL) {
		ikvrec_seterr(r, "no VP8 encoder (libvpx) in this FFmpeg", 0);
		goto fail;
	}
	r->vst = avformat_new_stream(r->fmt, NULL);
	r->venc = avcodec_alloc_context3(vc);
	r->venc->width = w;
	r->venc->height = h;
	r->venc->pix_fmt = AV_PIX_FMT_YUV420P;
	r->venc->time_base = (AVRational){1, fps};
	r->venc->framerate = (AVRational){fps, 1};
	r->venc->gop_size = fps * 2;
	r->venc->bit_rate = vbitrate;
	r->venc->thread_count = threads;
	r->venc->color_range = AVCOL_RANGE_MPEG;
	r->venc->colorspace = AVCOL_SPC_SMPTE170M;
	r->venc->color_primaries = AVCOL_PRI_SMPTE170M;
	r->venc->color_trc = AVCOL_TRC_SMPTE170M;
	if (r->fmt->oformat->flags & AVFMT_GLOBALHEADER) {
		r->venc->flags |= AV_CODEC_FLAG_GLOBAL_HEADER;
	}
	AVDictionary *vopt = NULL;
	char num[16];
	snprintf(num, sizeof(num), "%d", crf);
	av_dict_set(&vopt, "crf", num, 0);
	av_dict_set(&vopt, "deadline", "good", 0);
	snprintf(num, sizeof(num), "%d", cpuUsed);
	av_dict_set(&vopt, "cpu-used", num, 0);
	ret = avcodec_open2(r->venc, vc, &vopt);
	av_dict_free(&vopt);
	if (ret < 0) {
		ikvrec_seterr(r, "VP8 encoder", ret);
		goto fail;
	}
	avcodec_parameters_from_context(r->vst->codecpar, r->venc);
	r->vst->time_base = r->venc->time_base;
	r->vst->avg_frame_rate = r->venc->framerate;
	r->vframe = av_frame_alloc();
	r->vframe->format = AV_PIX_FMT_YUV420P;
	r->vframe->width = w;
	r->vframe->height = h;
	ret = av_frame_get_buffer(r->vframe, 0);
	if (ret < 0) {
		ikvrec_seterr(r, "video frame", ret);
		goto fail;
	}

	// Audio: Opus (FFmpeg's own encoder first: the one the game's builds ship).
	if (srcRate > 0) {
		const AVCodec *ac = avcodec_find_encoder_by_name("opus");
		if (ac == NULL) {
			ac = avcodec_find_encoder_by_name("libopus");
		}
		if (ac == NULL) {
			ikvrec_seterr(r, "no Opus encoder in this FFmpeg", 0);
			goto fail;
		}
		r->ast = avformat_new_stream(r->fmt, NULL);
		r->aenc = avcodec_alloc_context3(ac);
		r->aenc->sample_fmt = ikvrec_samplefmt(ac);
		r->aenc->sample_rate = ikvrec_samplerate(ac, srcRate);
		av_channel_layout_default(&r->aenc->ch_layout, 2);
		r->aenc->bit_rate = abitrate;
		r->aenc->time_base = (AVRational){1, r->aenc->sample_rate};
		r->aenc->strict_std_compliance = FF_COMPLIANCE_EXPERIMENTAL;
		if (r->fmt->oformat->flags & AVFMT_GLOBALHEADER) {
			r->aenc->flags |= AV_CODEC_FLAG_GLOBAL_HEADER;
		}
		ret = avcodec_open2(r->aenc, ac, NULL);
		if (ret < 0) {
			ikvrec_seterr(r, "Opus encoder", ret);
			goto fail;
		}
		avcodec_parameters_from_context(r->ast->codecpar, r->aenc);
		r->ast->time_base = r->aenc->time_base;

		AVChannelLayout stereo;
		av_channel_layout_default(&stereo, 2);
		ret = swr_alloc_set_opts2(&r->swr, &r->aenc->ch_layout, r->aenc->sample_fmt, r->aenc->sample_rate,
			&stereo, AV_SAMPLE_FMT_FLT, srcRate, 0, NULL);
		if (ret < 0 || (ret = swr_init(r->swr)) < 0) {
			ikvrec_seterr(r, "audio resampler", ret);
			goto fail;
		}
		r->srcRate = srcRate;
		r->fifo = av_audio_fifo_alloc(r->aenc->sample_fmt, 2, r->aenc->sample_rate);
		int fs = r->aenc->frame_size > 0 ? r->aenc->frame_size : 960;
		r->aframe = av_frame_alloc();
		r->aframe->format = r->aenc->sample_fmt;
		r->aframe->sample_rate = r->aenc->sample_rate;
		av_channel_layout_copy(&r->aframe->ch_layout, &r->aenc->ch_layout);
		r->aframe->nb_samples = fs;
		ret = av_frame_get_buffer(r->aframe, 0);
		if (ret < 0) {
			ikvrec_seterr(r, "audio frame", ret);
			goto fail;
		}
	}

	if (!(r->fmt->oformat->flags & AVFMT_NOFILE)) {
		ret = avio_open(&r->fmt->pb, path, AVIO_FLAG_WRITE);
		if (ret < 0) {
			ikvrec_seterr(r, "cannot create the file", ret);
			goto fail;
		}
	}
	ret = avformat_write_header(r->fmt, NULL);
	if (ret < 0) {
		ikvrec_seterr(r, "webm header", ret);
		goto fail;
	}
	r->headerWritten = 1;
	return r;

fail:
	snprintf(errOut, errLen, "%s", r->err);
	if (r->fmt != NULL && r->fmt->pb != NULL) {
		avio_closep(&r->fmt->pb);
	}
	sws_freeContext(r->sws);
	swr_free(&r->swr);
	if (r->fifo) av_audio_fifo_free(r->fifo);
	av_frame_free(&r->vframe);
	av_frame_free(&r->aframe);
	av_packet_free(&r->pkt);
	avcodec_free_context(&r->venc);
	avcodec_free_context(&r->aenc);
	avformat_free_context(r->fmt);
	free(r);
	return NULL;
}

// One video frame from 4-byte pixels (bgra: B,G,R,A order, else R,G,B,A),
// scaled to the video size. bottomUp: the first row is the picture's bottom
// (OpenGL).
static int ikvrec_video(ikvrec *r, const uint8_t *pix, int w, int h, int bgra, int bottomUp) {
	enum AVPixelFormat src = bgra ? AV_PIX_FMT_BGRA : AV_PIX_FMT_RGBA;
	if (r->sws == NULL || r->swsW != w || r->swsH != h || r->swsFmt != src) {
		sws_freeContext(r->sws);
		// Sprites stay sharp when the picture is enlarged; shrinking averages.
		int flags = (w <= r->venc->width && h <= r->venc->height) ? SWS_POINT : SWS_AREA;
		r->sws = sws_getContext(w, h, src, r->venc->width, r->venc->height, AV_PIX_FMT_YUV420P,
			flags | SWS_ACCURATE_RND, NULL, NULL, NULL);
		r->swsW = w;
		r->swsH = h;
		r->swsFmt = src;
		if (r->sws == NULL) {
			ikvrec_seterr(r, "video scaler", 0);
			return -1;
		}
	}
	int ret = av_frame_make_writable(r->vframe);
	if (ret < 0) {
		ikvrec_seterr(r, "video frame", ret);
		return ret;
	}
	const uint8_t *src_data[4] = {pix, NULL, NULL, NULL};
	int src_stride[4] = {w * 4, 0, 0, 0};
	if (bottomUp) {
		src_data[0] = pix + (size_t)(h - 1) * w * 4;
		src_stride[0] = -w * 4;
	}
	sws_scale(r->sws, src_data, src_stride, 0, h, r->vframe->data, r->vframe->linesize);
	r->vframe->pts = r->vpts++;
	ret = avcodec_send_frame(r->venc, r->vframe);
	if (ret < 0) {
		ikvrec_seterr(r, "VP8 encoder", ret);
		return ret;
	}
	return ikvrec_drain(r, r->venc, r->vst);
}

static int ikvrec_audio_frames(ikvrec *r, int flush) {
	int fs = r->aframe->nb_samples;
	while (av_audio_fifo_size(r->fifo) >= fs || (flush && av_audio_fifo_size(r->fifo) > 0)) {
		int n = av_audio_fifo_size(r->fifo);
		if (n > fs) {
			n = fs;
		}
		int ret = av_frame_make_writable(r->aframe);
		if (ret < 0) {
			ikvrec_seterr(r, "audio frame", ret);
			return ret;
		}
		r->aframe->nb_samples = n;
		av_audio_fifo_read(r->fifo, (void **)r->aframe->data, n);
		r->aframe->pts = r->apts;
		r->apts += n;
		ret = avcodec_send_frame(r->aenc, r->aframe);
		r->aframe->nb_samples = fs;
		if (ret < 0) {
			ikvrec_seterr(r, "Opus encoder", ret);
			return ret;
		}
		ret = ikvrec_drain(r, r->aenc, r->ast);
		if (ret < 0) {
			return ret;
		}
		if (n < fs) {
			break; // the last, short frame
		}
	}
	return 0;
}

// n stereo samples, interleaved floats at the source rate.
static int ikvrec_audio(ikvrec *r, const float *samples, int n) {
	if (r->aenc == NULL || n <= 0) {
		return 0;
	}
	int outMax = swr_get_out_samples(r->swr, n);
	uint8_t **out = NULL;
	int ret = av_samples_alloc_array_and_samples(&out, NULL, 2, outMax, r->aenc->sample_fmt, 0);
	if (ret < 0) {
		ikvrec_seterr(r, "audio buffer", ret);
		return ret;
	}
	const uint8_t *in[1] = {(const uint8_t *)samples};
	int got = swr_convert(r->swr, out, outMax, in, n);
	if (got > 0) {
		av_audio_fifo_write(r->fifo, (void **)out, got);
	}
	av_freep(&out[0]);
	av_freep(&out);
	if (got < 0) {
		ikvrec_seterr(r, "audio resampler", got);
		return got;
	}
	return ikvrec_audio_frames(r, 0);
}

// Flushes the encoders, writes the file's end and frees r.
static int ikvrec_close(ikvrec *r, char *errOut, int errLen) {
	int ret = 0;
	if (r->aenc != NULL) {
		// What the resampler still holds, then the last short frame.
		int outMax = swr_get_out_samples(r->swr, 0);
		if (outMax > 0) {
			uint8_t **out = NULL;
			if (av_samples_alloc_array_and_samples(&out, NULL, 2, outMax, r->aenc->sample_fmt, 0) >= 0) {
				int got = swr_convert(r->swr, out, outMax, NULL, 0);
				if (got > 0) {
					av_audio_fifo_write(r->fifo, (void **)out, got);
				}
				av_freep(&out[0]);
				av_freep(&out);
			}
		}
		if (ret >= 0) ret = ikvrec_audio_frames(r, 1);
		if (ret >= 0 && (ret = avcodec_send_frame(r->aenc, NULL)) >= 0) {
			ret = ikvrec_drain(r, r->aenc, r->ast);
		}
	}
	if (ret >= 0 && (ret = avcodec_send_frame(r->venc, NULL)) >= 0) {
		ret = ikvrec_drain(r, r->venc, r->vst);
	}
	if (r->headerWritten) {
		int t = av_write_trailer(r->fmt);
		if (ret >= 0 && t < 0) {
			ikvrec_seterr(r, "webm trailer", t);
			ret = t;
		}
	}
	if (ret < 0) {
		snprintf(errOut, errLen, "%s", r->err);
	}
	if (r->fmt->pb != NULL) {
		avio_closep(&r->fmt->pb);
	}
	sws_freeContext(r->sws);
	swr_free(&r->swr);
	if (r->fifo) av_audio_fifo_free(r->fifo);
	av_frame_free(&r->vframe);
	av_frame_free(&r->aframe);
	av_packet_free(&r->pkt);
	avcodec_free_context(&r->venc);
	avcodec_free_context(&r->aenc);
	avformat_free_context(r->fmt);
	free(r);
	return ret;
}

static const char *ikvrec_error(ikvrec *r) { return r->err; }
*/
import "C"

import (
	"errors"
	"runtime"
	"unsafe"
)

type webmOptions struct {
	width, height, fps int
	videoBitrate       int // bits per second: VP8's ceiling (crf mode)
	crf                int // VP8 quality, 4 (best) to 63
	cpuUsed            int // VP8 speed, 0 (slowest, smallest) to 16
	sampleRate         int // the game's mix rate; 0: no audio track
	audioBitrate       int
}

type webmWriter struct {
	r *C.ikvrec
}

func openWebm(path string, o webmOptions) (*webmWriter, error) {
	cpath := C.CString(path)
	defer C.free(unsafe.Pointer(cpath))
	var errBuf [256]C.char
	threads := runtime.NumCPU()
	if threads > 4 {
		threads = 4
	}
	r := C.ikvrec_open(cpath, C.int(o.width), C.int(o.height), C.int(o.fps), C.int(o.videoBitrate), C.int(o.crf),
		C.int(threads), C.int(o.cpuUsed), C.int(o.sampleRate), C.int(o.audioBitrate), &errBuf[0], C.int(len(errBuf)))
	if r == nil {
		return nil, errors.New(C.GoString(&errBuf[0]))
	}
	return &webmWriter{r: r}, nil
}

func (w *webmWriter) err() error {
	return errors.New(C.GoString(C.ikvrec_error(w.r)))
}

// video encodes one frame of w*h 4-byte pixels.
func (w *webmWriter) video(pix []byte, width, height int, bgra, bottomUp bool) error {
	if len(pix) < width*height*4 || width <= 0 || height <= 0 {
		return errors.New("video frame: wrong size")
	}
	if C.ikvrec_video(w.r, (*C.uint8_t)(unsafe.Pointer(&pix[0])), C.int(width), C.int(height),
		cBool(bgra), cBool(bottomUp)) < 0 {
		return w.err()
	}
	return nil
}

// audio encodes interleaved stereo samples (L, R, L, R, ...).
func (w *webmWriter) audio(samples []float32) error {
	if len(samples) < 2 {
		return nil
	}
	if C.ikvrec_audio(w.r, (*C.float)(unsafe.Pointer(&samples[0])), C.int(len(samples)/2)) < 0 {
		return w.err()
	}
	return nil
}

func (w *webmWriter) close() error {
	if w.r == nil {
		return nil
	}
	var errBuf [256]C.char
	ret := C.ikvrec_close(w.r, &errBuf[0], C.int(len(errBuf)))
	w.r = nil
	if ret < 0 {
		return errors.New(C.GoString(&errBuf[0]))
	}
	return nil
}

func cBool(b bool) C.int {
	if b {
		return 1
	}
	return 0
}
