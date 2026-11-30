-- onboarding.yaml OB-18 / D-135: the languages and roots detected in a
-- project's default branch, replaced by every onboarding check. One row per
-- language root.
CREATE TABLE onboarding_languages (
    project    TEXT NOT NULL,
    lang       TEXT NOT NULL,
    root       TEXT NOT NULL,   -- directory of the manifest, '.' for the repository root
    head       TEXT NOT NULL,   -- commit the detection is from
    checked_at TEXT NOT NULL,   -- RFC 3339, UTC
    PRIMARY KEY (project, lang, root)
);
