package thesvcs

import "testing"

func TestValidateBusinessCoreLibrarySpecUserRestrictions(t *testing.T) {
	cases := []struct {
		name    string
		body    string
		allowed bool
	}{
		{
			name:    "safe User lookup with safe where and sort allowed",
			body:    `{"root":{"type":"User","projection":["Id","UserId","FirstName","Active"],"where":{"and":[{"field":"Active","op":"eq","value":true},{"field":"UserId","op":"ilike","value":"%dr%"}]}},"sort":"FirstName ASC"}`,
			allowed: true,
		},
		{
			name:    "unsafe User where field rejected",
			body:    `{"root":{"type":"User","projection":["Id","UserId"],"where":{"field":"Preferences","op":"ilike","value":"%secret%"}}}`,
			allowed: false,
		},
		{
			name:    "unsafe User sort field rejected",
			body:    `{"root":{"type":"User","projection":["Id","UserId"]},"sort":"-Phone"}`,
			allowed: false,
		},
		{
			name:    "implied AssignedUser join without explicit safe projection rejected",
			body:    `{"root":{"type":"ServiceRequest","joins":{"AssignedUser":{}}}}`,
			allowed: false,
		},
		{
			name:    "parent where probing non-safe field on joined AssignedUser rejected",
			body:    `{"root":{"type":"ServiceRequest","joins":{"AssignedUser":{"type":"User","projection":["Id","UserId"]}},"where":{"field":"AssignedUser.Phone","op":"ilike","value":"%9%"}}}`,
			allowed: false,
		},
		{
			name:    "subquery User where validated without breaking outer ServiceRequest sort",
			body:    `{"root":{"type":"ServiceRequest","where":{"field":"AssignedUserId","op":"in_subquery","subquery":{"root":{"type":"User","projection":["Id"],"where":{"field":"Active","op":"eq","value":true}}}}},"sort":"OpeningDate DESC"}`,
			allowed: true,
		},
		{
			name:    "subquery User unsafe where rejected",
			body:    `{"root":{"type":"ServiceRequest","where":{"field":"AssignedUserId","op":"in_subquery","subquery":{"root":{"type":"User","projection":["Id"],"where":{"field":"Preferences","op":"ilike","value":"%x%"}}}}}}`,
			allowed: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, msg := validateBusinessCoreLibrarySpec([]byte(tc.body))
			if got != tc.allowed {
				t.Fatalf("got allowed=%v (msg=%q), want %v", got, msg, tc.allowed)
			}
		})
	}
}
