# Service Request Routing, User Groups & Dynamic RBAC

> For the high-level architectural summary, see [ARCHITECTURE.md](ARCHITECTURE.md). This document specifies the detailed entity schema, sequence flow, authorization matrix, and bulk-transfer payload contract.

---

## 1. Domain Entity Schema (`coremodel`)

```text
               +----------------------------------+
               |              Tenant              |
               +----------------------------------+
                                | 1
             +------------------+------------------+
             | *                                   | *
+-------------------------+             +-------------------------+
|          User           |             |        UserGroup        |
|-------------------------|             |-------------------------|
| UserId                  | 1         * | Code                    |
| FirstName, LastName     |<------------| Name, Description       |
| Email, Phone            |   Manager   | AssignmentStrategy      |
+-------------------------+             +-------------------------+
       | *           | *                       | 1
       | core.       | core.                   |
       | user_role   | user_group_user         |
       | *           | *                       | *
+---------------+    +-----------------------------+
|     Role      |    |       ServiceRequest        |
|---------------|    |-----------------------------|
| Category      |    | RequestNumber               |
| Code          |    | Title, Status, Priority     |
| Name          |    | AssignedGroup (*UserGroup)  |
| Description   |    | AssignedUser  (*User)       |
+---------------+    +-----------------------------+
```

* **`Role`** (`DeletableEntityWithEffective`): `Category` (e.g., `SYSTEM`, `OPERATIONS`, `CLINICAL`, `BILLING`), `Code` (tenant-unique via `HasUnique`, e.g., `ADMIN`, `MANAGER`, `USER`), `Name`, `Description`.
* **`RolePermission`** (`DeletableEntityWithEffective`, alias `rp`): `Role` (`*Role`, `belongs_to,notnull`), `Module` (glob/CSV pattern such as `hcpayer`, `core`, `hc*`, or `*`), `Entity` (glob/CSV pattern such as `Claim*`, `ServiceRequest*,Attachment`, or `*`), and boolean action flags `CanRead`, `CanCreate`, `CanUpdate`, `CanDelete` with tenant-scoped composite uniqueness on `(RoleId, Module, Entity)`.
* **`User`** (`DeletableEntityWithEffective`): `UserId` (tenant-unique), profile fields, `Roles []*Role` (`rel:"many_to_many,nullable"` → `core.user_role`), `HasRole(code string) bool`.
* **`UserGroup`** (`DeletableEntityWithEffective`): `Code` (tenant-unique), `Name`, `Description` (fed into LLM triage), `AssignmentStrategy` (`SELF_ASSIGN` | `RANDOM`), `Manager *User` (`manager_id`), `Users []*User` (`core.user_group_user`).
* **`ServiceRequest`** (`DeletableEntity`): `RequestNumber`, `Title`, `Description`, `Kind`, `Priority`, `Severity`, `Status`, `Parent`/`Children`, `AssignedGroup` (`assigned_group_id`), `AssignedUser` (`assigned_user_id`), `Category`, `SubCategory`, `Notes []*ServiceRequestNote` (immutable audit thread).

---

## 2. Two-Stage Routing & Assignment Sequence

```mermaid
sequenceDiagram
    autonumber
    actor Creator as User / API Client
    participant Hook as SR Lifecycle Hook
    participant LLM as LLM Triage Engine
    participant DB as Repository Engine
    actor GroupMember as Group Member
    actor Manager as Group Manager / Admin

    Note over Creator,Hook: Stage 1: Ticket Creation & Group Routing
    Creator->>Hook: POST /api/:mnemonic/s/core/sr
    alt AssignedGroup Omitted
        Hook->>LLM: TriageServiceRequest(kind, priority, title, description, candidate groups)
        LLM-->>Hook: Triage Result (Group, Reason)
        Hook->>Hook: Set AssignedGroup = Triaged Group
    else AssignedGroup Supplied
        Hook->>Hook: Validate group is active in tenant
    end

    alt Strategy == RANDOM & AssignedUser Omitted
        Hook->>DB: Pick random active member in AssignedGroup
        Hook->>Hook: Set AssignedUser = Random Member
    else Strategy == SELF_ASSIGN
        Hook->>Hook: Leave AssignedUser nil (queued in group)
    end
    Hook->>DB: Persist ServiceRequest + Immutable Audit Note

    Note over GroupMember,Manager: Stage 2: Assignment & Anti-Poaching Governance
    alt Member Self-Assignment
        GroupMember->>Hook: POST /api/:mnemonic/s/core/sr/:id (AssignedUser = self)
        Hook->>Hook: Verify actor is active member of AssignedGroup
        Hook->>Hook: Transition Status: OPEN -> IN_PROGRESS
        Hook->>DB: Update AssignedUser + Append Audit Note
    else Peer Claim on Active Assignee's Ticket
        GroupMember->>Hook: POST /api/:mnemonic/s/core/sr/:id (AssignedUser = self)
        Hook-->>GroupMember: 403 Forbidden (Anti-poaching protection)
    else Manager / Admin / Assignee Reassignment
        Manager->>Hook: POST /api/:mnemonic/s/core/sr/:id (AssignedUser / AssignedGroup)
        Hook->>Hook: Verify actor is Manager, Admin, or Current Assignee
        Hook->>DB: Update Assignment + Append Audit Note
    end
```

---

## 3. Authorization & Anti-Poaching Rules

| Scenario | Permitted Actors | Behavior |
| :--- | :--- | :--- |
| **Claim unassigned group ticket** | Active member of `AssignedGroup`, group `Manager`, `ADMIN`/`MANAGER` | Sets `AssignedUser`, transitions `OPEN` → `IN_PROGRESS`, appends audit note. |
| **Reassign active assignee's ticket** | Current `AssignedUser` (handoff/release), group `Manager`, `ADMIN`/`MANAGER` | Peer claim attempts by other members return `403 Forbidden`. Unlocks automatically if assignee becomes inactive or leaves the group. |
| **Cross-group rerouting** | Current `AssignedUser`, group `Manager`, `ADMIN`/`MANAGER` | Clears `AssignedUser` if they are not an active member of the target group. `SELF_ASSIGN` groups queue the ticket unassigned; `RANDOM` groups immediately auto-assign a random active member (falling back to unassigned if no eligible active member exists). |

---

## 4. Bulk Transfer Contract (`POST /api/:mnemonic/s/core/sr/transfer`)

Used for administrative handoffs (e.g., leave or team rebalancing), complementing automatic re-queuing on `DELETE /api/:mnemonic/s/core/u/:id` (`userLifecycleHook.AfterDelete`):

```json
{
  "from_user_id": "user_a",
  "to_user_id": "user_b",
  "user_group_id": 12,
  "reason": "Transferring open tickets prior to scheduled leave"
}
```

* Validates that `to_user_id` is an active member of `user_group_id`. When `to_user_id` is omitted, `SELF_ASSIGN` groups queue the tickets unassigned, while `RANDOM` groups auto-assign a random active member (excluding `from_user_id`), falling back to unassigned only if no eligible active member exists.
* Reassigns all unresolved tickets (`Status NOT IN ('RESOLVED', 'CLOSED')`) and appends immutable `ServiceRequestNote` audit records in a single transaction.

---

## 5. Phase 1 Pattern-Based Entity/Verb RBAC (`core.role_permission`)

* **Tenant Mode (`TenantConfig.rbac_mode`)**: Configured per tenant as `enforce` (default, coercing empty/legacy `off` values, rejecting unauthorized operations with `403 ErrAuthorization`) or `audit` (evaluates permissions and logs `rbac.audit.would_deny` warnings via `modules/authz*.go` without blocking). Published read-only via `GET /api/:mnemonic/info` (`RBACMode`).
* **Glob & CSV Pattern Syntax (`MatchPattern` / `ValidatePattern`)**: Both `Module` and `Entity` accept case-insensitive comma-separated `path.Match` patterns (`*`, `?`, `[a-z]`, e.g. `hc*`, `Claim*,Policy`, `*Bill*`, `*`), validated by `rolePermissionLifecycleHook` on write so concise rules cover entire modules or entity families. Note that embedded cross-domain structures such as `coremodel.Address` (`core.Address`) must be granted on module `core`.
* **Union Evaluation & Caching**: `loadEffectivePermissionsFromDB` gathers all active, in-window roles for the actor across both `core.user_role` and `core.user_role_assignment`, combining matching rules with logical OR across `CanRead`, `CanCreate`, `CanUpdate`, and `CanDelete` (transient DB errors return `core.ErrSystem` rather than poisoning the cache). Results are cached per `(tenant, userId)` for 60s and invalidated immediately via `InvalidateAuthzCache` on `Role`, `RolePermission`, `User`, and `UserRoleAssignment` mutations within the mutating process; cross-process changes made in `startadmin` converge on `startsvcs` within the 60s TTL (accepted Phase 1 eventual-consistency trade-off). Tenant administrators (`userId == mnemonic`), system contexts, and trusted internal framework calls tagged with `core.WithAuthChannel(ctx, core.ChannelInternal)` bypass RBAC checks. Active role holders receive implicit read access to `core.User`/`core.Tenant`, and `core.ServiceRequest` readers receive implicit read access to `core.UserGroup`, whereas zero-role users are denied.
* **Enforcement Points**: `modules/base/basep.go` (`authorizeLibraryRequest` and `authorizeSegments`), guarded relation hydration (`HydrateEntitiesWithGuard` / `TableReadGuard` on `GET ?depth=N`), `persistSingleEntity` & `processOtherRelations` (deep-graph `POST` `CREATE`/`UPDATE`, `ManyToMany` parent `UPDATE` + linked target `READ`), `enforceNodeBoundaries` (`/library` `READ` across all referenced aliases), `handleAttachmentContent` (`core.Attachment` streaming `READ`/`UPDATE`), `handleSRTransfer` (`ServiceRequest` `UPDATE`), `DataTools`, and `/s/agent/da/schema` (`TableDTO.actions` filtering with `Cache-Control: private, no-cache` and `u=<user>|p=<permHash>|` salted ETags). *(Note: OLAP tools in `olap_catalog_<module>.json` still evaluate static role codes in Phase 1 and will bridge onto `RolePermission` in Phase 2.)*
* **Control-Plane Management (`theadmin`)**: `RolePermissionsMatrix.jsx` in `theui/theadmin` queries `GET /api/:mnemonic/admin/i/entities` and manages `rp` rules in `theadmin`, while business-plane endpoints (`/api/:mnemonic/s/core/rp` and `POST /library`) remain blocked in `thesvcs/adminp.go`.
