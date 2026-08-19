-- GAP-01: persist the S3 object versionId the signature image was confirmed
-- at, so GetSignatureURL can pin the presigned GET to that exact version
-- instead of whatever happens to be "current" in the bucket at read time
-- (which a subsequent re-upload, or an out-of-order CRR replication event,
-- could have changed). NULL for rows uploaded before this column existed —
-- PresignGet treats an empty version as "unpinned" for backward
-- compatibility.
ALTER TABLE public.users ADD COLUMN signature_version_id text;
