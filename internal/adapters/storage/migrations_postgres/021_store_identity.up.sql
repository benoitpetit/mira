-- Claims select one owner without merging historical duplicates.
CREATE TABLE memory_identity_claims (
    identity_key BYTEA PRIMARY KEY NOT NULL,
    verbatim_id UUID NOT NULL REFERENCES verbatim(id) ON DELETE CASCADE DEFERRABLE INITIALLY DEFERRED
);
CREATE INDEX memory_claim_owner ON memory_identity_claims(verbatim_id);
INSERT INTO memory_identity_claims(identity_key, verbatim_id)
SELECT sha256(convert_to(jsonb_build_array(v.content,v.wing,v.room,v.kind,f.ftype,v.valid_from,v.valid_until)::text,'UTF8')), v.id
FROM verbatim v JOIN fingerprints f ON f.verbatim_id=v.id
WHERE v.lifecycle_state='active'
ORDER BY v.created_at, v.id, f.id
ON CONFLICT(identity_key) DO NOTHING;

-- A replacement temporarily removes T0 inside its transaction; keep events
-- attached to the stable ID across that operation.
CREATE TABLE memory_provenance (
    event_id BIGSERIAL PRIMARY KEY,
    verbatim_id UUID NOT NULL REFERENCES verbatim(id) DEFERRABLE INITIALLY DEFERRED,
    provenance JSONB NOT NULL
);
CREATE INDEX memory_provenance_owner ON memory_provenance(verbatim_id,event_id);
INSERT INTO memory_provenance(verbatim_id,provenance)
SELECT id, metadata -> 'provenance' FROM verbatim WHERE metadata ? 'provenance';
