-- Geo-Ready PostgreSQL schema extension for stravin-review (ADR-0007 §1.3 / platform#432):
-- Adds governed organization custom-property schemas (review.org_property_definitions)
-- and repository custom property values (custom_properties_json on review.repositories).
-- Guardrails: composite PK (tenant_id, id), leading tenant_id on all secondary indexes,
-- unbounded TEXT / TEXT[] / JSONB / TIMESTAMPTZ, no VARCHAR(N).

CREATE TABLE IF NOT EXISTS review.org_property_definitions (
    tenant_id TEXT NOT NULL,
    id TEXT NOT NULL,
    org_id TEXT NOT NULL,
    org_path TEXT NOT NULL DEFAULT '',
    name TEXT NOT NULL,
    allowed_values TEXT[] NOT NULL DEFAULT '{}',
    required BOOLEAN NOT NULL DEFAULT FALSE,
    editor_min_role TEXT NOT NULL DEFAULT 'admin',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (tenant_id, id)
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_org_property_definitions_tenant_org_name
    ON review.org_property_definitions (tenant_id, org_id, name);

CREATE INDEX IF NOT EXISTS idx_org_property_definitions_tenant_org
    ON review.org_property_definitions (tenant_id, org_id);

ALTER TABLE review.repositories
    ADD COLUMN IF NOT EXISTS custom_properties_json JSONB NOT NULL DEFAULT '{}'::jsonb;
