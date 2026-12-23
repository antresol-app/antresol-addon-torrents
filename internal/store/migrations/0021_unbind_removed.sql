-- Downloads the admin removed from the list kept their ref on the library's
-- files, so the core never let the files go. Their refs are unbound like
-- those of a release the core did not answer (acquire.Service.retryUnbinds).
INSERT OR IGNORE INTO pending_unbinds (infohash)
SELECT lower(infohash) FROM download_history
WHERE end_reason = 'removed'
  AND lower(infohash) NOT IN (SELECT lower(infohash) FROM torrents);
