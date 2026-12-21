import { useEffect, useRef } from "react";
import { mediaUrl, type Asset } from "../api";

/**
 * Plays a post's video in a plain <video> element, so seeking (e.g. jumping
 * to a pose's timestamp via videoRef.current.currentTime) works the same for
 * every source:
 *  - hosted videos (Bunny) stream HLS from the CDN: natively where the
 *    browser supports HLS (Safari, iOS), otherwise through hls.js, which is
 *    loaded only when needed;
 *  - local videos (development) play the MP4 served by our API.
 */
export function VideoPlayer({
  video,
  videoRef,
  className,
}: {
  video: Asset;
  videoRef?: React.RefObject<HTMLVideoElement | null>;
  className?: string;
}) {
  const ownRef = useRef<HTMLVideoElement>(null);
  const ref = videoRef ?? ownRef;
  const hls = video.playback?.hls;
  const poster = video.poster_asset_id ? mediaUrl(video.poster_asset_id) : video.playback?.poster;

  useEffect(() => {
    const el = ref.current;
    if (!el) return;
    if (!hls) {
      el.src = mediaUrl(video.id);
      return;
    }
    if (el.canPlayType("application/vnd.apple.mpegurl")) {
      el.src = hls;
      return;
    }
    let destroy: (() => void) | undefined;
    let cancelled = false;
    // The light build (no subtitles/DRM/alt audio) is all we need: ~40% smaller.
    import("hls.js/light").then(({ default: Hls }) => {
      if (cancelled) return;
      if (!Hls.isSupported()) {
        el.src = video.playback?.mp4 || hls; // last resort
        return;
      }
      const player = new Hls();
      player.loadSource(hls);
      player.attachMedia(el);
      destroy = () => player.destroy();
    });
    return () => {
      cancelled = true;
      destroy?.();
    };
  }, [hls, video.id]);

  return <video ref={ref} controls playsInline preload="metadata" className={className} poster={poster} />;
}
