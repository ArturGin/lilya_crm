import { Upload } from "tus-js-client";
import { api, ApiError, upload, type PostDetail, type UploadHandle } from "./api";

interface DirectUpload {
  asset_id: number;
  upload: {
    endpoint: string;
    headers: Record<string, string>;
    metadata: Record<string, string>;
  };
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

  let tus: Upload | null = null;
  let aborted = false;
  const promise = (async () => {
    const created = await api.post<DirectUpload>(`/admin/posts/${postId}/video/uploads`, {
      filename: file.name,
      size: file.size,
    });
    if (aborted) throw new ApiError(0, "aborted", "upload cancelled");
    await new Promise<void>((resolve, reject) => {
      tus = new Upload(file, {
        endpoint: created.upload.endpoint,
        headers: created.upload.headers,
        metadata: created.upload.metadata,
        chunkSize: 50 * 1024 * 1024,
        retryDelays: [0, 3000, 10000, 30000, 60000],
        // Lets a reload resume the same file instead of starting over.
        storeFingerprintForResuming: true,
        removeFingerprintOnSuccess: true,
        onProgress: (sent, total) => total > 0 && onProgress(sent / total),
        onSuccess: () => resolve(),
        onError: (err) => reject(new ApiError(0, "upload_failed", err.message)),
      });
      tus.findPreviousUploads().then((previous) => {
        if (aborted) return reject(new ApiError(0, "aborted", "upload cancelled"));
        if (previous.length > 0) tus!.resumeFromPreviousUpload(previous[0]);
        tus!.start();
      });
    });
    return api.post<PostDetail>(`/admin/posts/${postId}/video/uploads/${created.asset_id}/complete`);
  })();
  return {
    promise,
    abort: () => {
      aborted = true;
      void (tus as Upload | null)?.abort(true);
    },
  };
}
