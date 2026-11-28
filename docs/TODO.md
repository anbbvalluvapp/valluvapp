# AnBB valluvapp — Engineering Roadmap & TODO

AnBB valluvapp is a code-first enterprise accelerator under active evolution. This document tracks the next major engineering milestones across data modeling, extensibility, domain coverage, analytics, security, and verification.

---

## 1. Verify & Strengthen the Data Model (`dmodelcore/`, `dmodels/`)
- Audit every existing entity across `core`, `agent`, `batch`, `hcpayer`, `hcprovider`, and `finrbank` for schema completeness, field lengths, nullability, `min`/`max` constraints, and `HasUnique` composite business keys.
- Verify all `belongs_to`, `has_many`, `many_to_many` (`schemaa.a_b` bridge), and polymorphic `linked_to` relationships for referential integrity, cascading soft-deletes, and clean batch hydration (`HydrateEntities`).
- Validate `HasDisplaySpec`, `HasReadOnlyVirtual`, and `HasOLAPSpec` annotations so UI projections, DDL generation (`translatetodb`), and OLAP E+T triggers stay 100% consistent across PostgreSQL, MySQL, and MariaDB.

## 2. Add Default Hooks (`shared/`, `modules/`, `tenants/`)
- Provide out-of-the-box default request interceptors and entity lifecycle hooks (`BeforeCreate`, `AfterCreate`, `BeforeUpdate`, `AfterUpdate`, `BeforeDelete`, `AfterDelete`) for common cross-cutting domain rules (normalization, default population, audit enrichment, and validation).
- Establish clean starter templates and conventions so new tenants can inherit baseline hook behaviors and override only what is unique to their business rules.

## 3. Expand Vertical Domain Models & Modules (`dmodels/`, `modules/`)
- Design and add new reference domain data models and matching business modules across additional industry verticals (e.g., supply chain/inventory, manufacturing, insurance/underwriting, retail/commerce, HR/workforce, and public sector/case management).
- Keep every new domain strictly model-driven so it automatically inherits the 3-verb REST pipeline, multi-tenant persistence, batch ingestion, and adaptive React UI without boilerplate.

## 4. Expand OLAP Tools & Analytical Catalogs (`modules/agent/`, `persistence/`)
- Add richer domain-specific analytical tools and composable single-table additive cubes (`olap_catalog_<module>.json`) aligned with every enhancement to existing and newly introduced domain models.
- Expand cohort, trend, SLA, and operational KPI queries while preserving strict dialect parity (PostgreSQL, MySQL, MariaDB), tenant isolation, and `ScopeGroup` / role-tenure RBAC enforcement.

## 5. Strengthen Security (`thesvcs/`, `modules/`, `persistence/`, `shared/`)
- Conduct systematic threat-model and trust-boundary reviews across authentication, `HttpOnly` tenant-scoped JWT sessions, RBAC, conceptual geography (`ScopeGroup`), and spatiotemporal role tenure (`UserRoleAssignment`).
- Harden out-of-process tenant hook IPC boundaries, input/SQL validation, rate/SLA enforcement (`/s/` vs `/lr/s/`), secrets handling, and audit logging.
- Add negative security test suites covering cross-tenant access attempts, privilege escalation, stale-version overwrites, and malformed payloads.

## 6. Build a Comprehensive End-to-End Test Harness (`vapp_test/`, `modules/batch/`)
- Expand automated unit, integration, and volume test suites covering the full stack:
  - Dialect parity tests across PostgreSQL, MySQL, and MariaDB (`translatetodb`, OLTP CRUD, OCC, soft-deletes, and `loadolap`).
  - Out-of-process tenant hook IPC lifecycle, error isolation, and blue/green hot-reload tests.
  - **Offline batch processing (`runbatch`) harness**: hierarchical CSV, JSON, and NDJSON ingestion, natural-key resolution, parallel chunk barriers, `.ckpt` checkpoint/resume under `SIGINT`/`SIGTERM`, `.err.*` replay files, and scheduler exit-code verification.
  - Agentic OLTP (`DataAgent`) and OLAP (`AnalyticAgent`) tool execution, RBAC enforcement, and NDJSON streaming regression tests.
  - End-to-end UI smoke and contract tests ensuring metadata-driven forms, grids, Service Requests, and Analytics charts remain in sync with backend schemas.

## 7. Tenant Admin UI, System Admin UI & Group SR Workqueue (`theui/`, `thesvcs/`)
- **Tenant Admin Console**: Provide a dedicated UI for tenant administrators to manage users, roles, `UserGroup` memberships, `ScopeGroup` assignments, and tenant-level configuration (cloud LLM API keys, local Ollama inference URLs/models, long-running SLA timeouts, and custom themes) without manual JSON/CLI edits.
- **System Admin Console**: Provide a system-level administrative UI to onboard, update, and deactivate tenants (`managetenant` parity), inspect tenant health/hook status, and manage platform-wide settings.
- **Pending Service Request Dashboard (Assigned + Group Queue)**: `WorkspaceShell.jsx` currently displays pending `ServiceRequest` items assigned directly to the logged-in user; extend it to also surface pending/unassigned SRs routed to any `UserGroup` the logged-in user belongs to (supporting one-click self-assignment for `SELF_ASSIGN` queues).
- **Locales support** Add more locale specific configurations to support UI and logging

---
© 2026 AnBB (Āṅgirasa, Bārhaspatya, Bhāradvāja)
