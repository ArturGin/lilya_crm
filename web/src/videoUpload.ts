import { Upload } from "tus-js-client";
import { api, ApiError, upload, type PostDetail, type UploadHandle } from "./api";

interface DirectUpload {
  asset_id: number;
  upload: {
    endpoint: string;
    headers: Record<string, string>;
    metadata: Record<string, string>;
    expires_at: string;
  };
}

// An unfinished upload is remembered so that choosing the same file again
// (after a reload or a lost connection) continues it. The asset must be
// remembered along with the TUS URL: a newly registered one would point at a
// different, empty video on the host.
const pendingKey = (postId: number, f: File) => `video-upload:${postId}:${f.name}:${f.size}:${f.lastModified}`;

function loadPending(key: string): DirectUpload | null {
  try {
    const saved = JSON.parse(localStorage.getItem(key) ?? "null") as DirectUpload | null;
    // The signature must outlive the rest of the upload; leave it an hour.
    return saved && Date.parse(saved.upload.expires_at) > Date.now() + 3600_000 ? saved : null;
  } catch {
    return null;
  }
}

function savePending(key: string, value: DirectUpload | null) {
  try {
    if (value) localStorage.setItem(key, JSON.stringify(value));
    else localStorage.removeItem(key);
  } catch {
    /* storage unavailable: the upload works, it just can't be resumed */
  }
}

/**
 * Uploads a post's video.
 *
 * "direct" (production, video host configured): the server registers the
 * video with the host, the browser uploads the file straight to the host
 * with TUS (resumable, any size, never passes through our server), then
 * tells the server the upload is complete.
 * "server" (local development): multipart upload to our API.
 */
export function uploadVideo(
  postId: number,
  file: File,
  mode: "direct" | "server",
  onProgress: (fraction: number) => void,
): UploadHandle<PostDetail> {
  if (mode !== "direct") return upload<PostDetail>(`/admin/posts/${postId}/video`, file, {}, onProgress);

  const key = pendingKey(postId, file);
  const cancelled = () => new ApiError(0, "aborted", "upload cancelled");
  let tus: Upload | null = null;
  let aborted = false;
  let rejectUpload: ((err: ApiError) => void) | null = null;
  const promise = (async () => {
    const created =
      loadPending(key) ??
      (await api.post<DirectUpload>(`/admin/posts/${postId}/video/uploads`, {
        filename: file.name,
        size: file.size,
      }));
    if (aborted) throw cancelled();
    savePending(key, created);
    await new Promise<void>((resolve, reject) => {
      rejectUpload = reject;
      const up = new Upload(file, {
        endpoint: created.upload.endpoint,
        headers: created.upload.headers,
        metadata: created.upload.metadata,
        chunkSize: 50 * 1024 * 1024,
        retryDelays: [0, 3000, 10000, 30000, 60000],
        // Ties the stored TUS URL to this asset (the default is per file).
        fingerprint: () => Promise.resolve(`video-asset-${created.asset_id}`),
        storeFingerprintForResuming: true,
        removeFingerprintOnSuccess: true,
        onProgress: (sent, total) => total > 0 && onProgress(sent / total),
        onSuccess: () => {
          savePending(key, null);
          resolve();
        },
        onError: (err) => {
          // Refused by the host (not a network failure): start afresh next time.
          const status = "originalResponse" in err ? (err.originalResponse?.getStatus() ?? 0) : 0;
          if (status >= 400 && status < 500) savePending(key, null);
          reject(new ApiError(0, "upload_failed", err.message));
        },
      });
      tus = up;
      up.findPreviousUploads().then((previous) => {
        if (aborted) return;
        if (previous.length > 0) up.resumeFromPreviousUpload(previous[0]);
        up.start();
      }, reject);
    });
    return api.post<PostDetail>(`/admin/posts/${postId}/video/uploads/${created.asset_id}/complete`);
  })();
  return {
    promise,
    abort: () => {
      aborted = true;
      savePending(key, null);
      // tus reports nothing on abort, so settle the promise ourselves.
      rejectUpload?.(cancelled());
      (tus as Upload | null)?.abort(true).catch(() => {});
    },
  };
}
