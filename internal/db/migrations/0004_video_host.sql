-- Videos stored on an external video host (Bunny Stream). host is NULL for
-- files kept in our own storage; external_id is the video's id on the host.
-- storage_key stays NOT NULL: hosted videos use a "host:<name>/<id>" marker.
ALTER TABLE media_assets ADD COLUMN host TEXT;
ALTER TABLE media_assets ADD COLUMN external_id TEXT;
CREATE UNIQUE INDEX media_assets_external_idx ON media_assets (host, external_id) WHERE external_id IS NOT NULL;
