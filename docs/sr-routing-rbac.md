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
