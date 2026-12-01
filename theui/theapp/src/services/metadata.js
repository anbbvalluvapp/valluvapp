/**
 * Model definitions and metadata schemas for dynamic UI views.
 * Each schema defines translation keys (titleKey, labelKey, headerKey)
 * with English fallbacks for maximum resilience.
 */

export const uiModels = {
    searchView: {
        titleKey: "models.searchTitle",
        title: "Dynamic Query Workspace",
        fields: [
            {
                id: "txId",
                type: "text",
                labelKey: "models.fieldTxId",
                label: "Transaction Hash / Reference",
                placeholderKey: "models.fieldTxIdPlaceholder",
                placeholder: "Enter ID..."
            },
            {
                id: "bizUnit",
                type: "select",
                labelKey: "models.fieldBizUnit",
                label: "Operational Division",
                options: ["Global Markets", "Asset Management", "Retail Bank"],
                optionKeys: ["models.optGlobalMarkets", "models.optAssetManagement", "models.optRetailBank"]
            },
            {
                id: "postDate",
                type: "date",
                labelKey: "models.fieldPostDate",
                label: "Value Date"
            }
        ],
        actions: [
            {
                id: "search",
                labelKey: "models.searchBtn",
                label: "Execute Search",
                variant: "primary"
            }
        ]
    },
    dashboardView: {
        titleKey: "models.dashboardTitle",
        title: "Personalized Task Queue",
        columns: [
            { headerKey: "models.colSystemId", header: "System ID", key: "id" },
            { headerKey: "models.colPriority", header: "Priority", key: "priority" },
            { headerKey: "models.colDesc", header: "Description Status", key: "desc" },
            { headerKey: "models.colAssignedUser", header: "Assigned User", key: "assignedUser" },
            { headerKey: "models.colAge", header: "Assigned Age", key: "age" }
        ],
        data: [
            { id: "TX-9021", priority: "CRITICAL", priorityKey: "models.priorityCritical", desc: "Liquidity ledger mismatch reconciliation", age: "2h" },
            { id: "TX-4821", priority: "HIGH", priorityKey: "models.priorityHigh", desc: "Cross-border compliance batch hold", age: "4h" },
            { id: "TX-1102", priority: "MEDIUM", priorityKey: "models.priorityMedium", desc: "Settlement configuration routine check", age: "1d" }
        ]
    },
    onDemandTabs: [
        {
            id: "tab1",
            titleKey: "models.tabPortfolioAnalytics",
            title: "Portfolio Analytics",
            type: "form",
            fields: [{ id: "p1", type: "text", labelKey: "models.fieldPortfolioId", label: "Portfolio ID" }]
        },
        {
            id: "tab2",
            titleKey: "models.tabRiskParameters",
            title: "Risk Parameters",
            type: "table",
            columns: [
                { headerKey: "models.colFactor", header: "Factor", key: "f" },
                { headerKey: "models.colValue", header: "Value", key: "v" }
            ],
            data: [{ f: "Alpha", v: "1.24" }]
        },
        {
            id: "tab3",
            titleKey: "models.tabComplianceAudit",
            title: "Compliance Audit",
            type: "form",
            fields: [{ id: "c1", type: "text", labelKey: "models.fieldAuditNote", label: "Audit Note" }]
        },
        {
            id: "tab4",
            titleKey: "models.tabSettlementEngine",
            title: "Settlement Engine",
            type: "form",
            fields: [{ id: "s1", type: "text", labelKey: "models.fieldRoutingCode", label: "Routing Code" }]
        },
        {
            id: "tab5",
            titleKey: "models.tabFxSpotDesk",
            title: "FX Spot Desk",
            type: "form",
            fields: [{ id: "fx1", type: "text", labelKey: "models.fieldCurrencyPair", label: "Currency Pair" }]
        },
        {
            id: "tab6",
            titleKey: "models.tabSystemDiagnostic",
            title: "System Diagnostic",
            type: "form",
            fields: [{ id: "d1", type: "text", labelKey: "models.fieldNodeId", label: "Node ID" }]
        }
    ]
};