-- A wizard answer owns only the overrides it generated. Existing overrides
-- remain manual; no attempt to infer provenance from their values.
-- +goose Up
ALTER TABLE quality_profile_scores
    ADD COLUMN wizard_question text NOT NULL DEFAULT '',
    ADD CONSTRAINT quality_profile_scores_wizard CHECK
        (wizard_question = '' OR (user_score IS NOT NULL AND btrim(wizard_question) = wizard_question));

-- +goose Down
-- Preserve effective values. On downgrade the overrides are manual, not lost.
ALTER TABLE quality_profile_scores DROP CONSTRAINT quality_profile_scores_wizard,
    DROP COLUMN wizard_question;
