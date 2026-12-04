package adminkit_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/infinverse/adminkit"
)

func TestDemoManifestIsValid(t *testing.T) {
	m := sampleManifest(t)
	if ps := m.Validate(); len(ps) > 0 {
		t.Fatalf("demo manifest: %v", ps)
	}
	// JSON 往返後仍然有效（Console 從 JSON 讀取）
	b, _ := json.Marshal(m)
	var back adminkit.Manifest
	if err := json.Unmarshal(b, &back); err != nil {
		t.Fatal(err)
	}
	if ps := back.Validate(); len(ps) > 0 {
		t.Fatalf("round trip: %v", ps)
	}
}

func TestValidateFindsProblems(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(m *adminkit.Manifest)
		want   string
	}{
		{"missing english", func(m *adminkit.Manifest) { m.App.Name.EN = "" }, "app.name: en is required"},
		{"contract", func(m *adminkit.Manifest) { m.Contract = 2 }, "contract: must be 1"},
		{"app key", func(m *adminkit.Manifest) { m.App.Key = "Demo" }, "app.key"},
		{"standard permission", func(m *adminkit.Manifest) { m.Permissions = m.Permissions[1:] }, `standard permission "users.view"`},
		{"standard restriction", func(m *adminkit.Manifest) { m.Restrictions = m.Restrictions[1:] }, `standard restriction "app"`},
		{"unknown permission", func(m *adminkit.Manifest) { m.Resources[0].Actions[0].Permission = "nope" }, `unknown permission "nope"`},
		{"duplicate resource", func(m *adminkit.Manifest) { m.Resources[1].Key = "posts" }, `duplicate key "posts"`},
		{"field type", func(m *adminkit.Manifest) { m.Resources[0].List.Columns[0].Type = "html" }, `unknown field type "html"`},
		{"enum without options", func(m *adminkit.Manifest) { m.Resources[0].List.Columns[2].Options = nil }, "at least one option"},
		{"danger without confirm", func(m *adminkit.Manifest) { m.Resources[0].Actions[1].Confirm = nil }, "danger actions need a confirmation"},
		{"when unknown field", func(m *adminkit.Manifest) { m.Resources[0].Actions[0].When = map[string][]string{"nope": {"x"}} }, `unknown field "nope"`},
		{"list section filter", func(m *adminkit.Manifest) { m.User.Sections[0].Filter = map[string]string{"nope": "{ref}"} }, `has no filter "nope"`},
		{"substitution", func(m *adminkit.Manifest) { m.User.Sections[0].Filter = map[string]string{"author": "{sub}"} }, "only {id} and {ref}"},
		{"secret outside settings", func(m *adminkit.Manifest) {
			m.Resources[0].Actions[0].Form = []adminkit.Input{{Key: "k", Name: adminkit.T("k", "k"), Type: "text", Secret: true}}
		}, "only for text fields in settings"},
		{"summary link filter", func(m *adminkit.Manifest) { m.Summary[0].Link.Filters = map[string]string{"nope": "x"} }, `has no filter "nope"`},
		{"reserved filter", func(m *adminkit.Manifest) { m.Resources[0].List.Filters[1].Key = "q" }, `key "q" is reserved`},
		{"private users.view", func(m *adminkit.Manifest) { m.Permissions[0].Private = true }, "cannot be private"},
		{"roles need roles.manage", func(m *adminkit.Manifest) {
			m.Permissions = append(m.Permissions[:3], m.Permissions[4:]...)
		}, `"roles.manage" is required`},
		{"item action without detail", func(m *adminkit.Manifest) {
			m.Resources[1].Actions = []adminkit.Action{{Key: "x", Name: adminkit.T("x", "x"), Permission: "posts.view"}}
		}, "item actions need a detail page"},
		{"reorder unknown action", func(m *adminkit.Manifest) {
			m.Resources[0].List.ReorderAction = "reorder"
		}, `unknown action "reorder"`},
		{"reorder non-collection scope", func(m *adminkit.Manifest) {
			m.Resources[0].List.ReorderAction = "approve"
		}, `must have scope "collection"`},
		{"reorder step_up", func(m *adminkit.Manifest) {
			m.Resources[0].Actions = append(m.Resources[0].Actions, adminkit.Action{
				Key: "reorder", Name: adminkit.T("調整順序", "Reorder"), Permission: "posts.moderate", Scope: adminkit.ScopeCollection, StepUp: true,
				Form: []adminkit.Input{{Key: "ids", Name: adminkit.T("順序", "Order"), Type: adminkit.InputTags, Required: true}},
			})
			m.Resources[0].List.ReorderAction = "reorder"
		}, `cannot require step_up`},
		{"reorder reason", func(m *adminkit.Manifest) {
			m.Resources[0].Actions = append(m.Resources[0].Actions, adminkit.Action{
				Key: "reorder", Name: adminkit.T("調整順序", "Reorder"), Permission: "posts.moderate", Scope: adminkit.ScopeCollection, Reason: adminkit.ReasonOptional,
				Form: []adminkit.Input{{Key: "ids", Name: adminkit.T("順序", "Order"), Type: adminkit.InputTags, Required: true}},
			})
			m.Resources[0].List.ReorderAction = "reorder"
		}, `cannot require a reason`},
		{"reorder confirm", func(m *adminkit.Manifest) {
			m.Resources[0].Actions = append(m.Resources[0].Actions, adminkit.Action{
				Key: "reorder", Name: adminkit.T("調整順序", "Reorder"), Permission: "posts.moderate", Scope: adminkit.ScopeCollection, Confirm: adminkit.TP("確定。", "Confirm."),
				Form: []adminkit.Input{{Key: "ids", Name: adminkit.T("順序", "Order"), Type: adminkit.InputTags, Required: true}},
			})
			m.Resources[0].List.ReorderAction = "reorder"
		}, `cannot require confirmation`},
		{"reorder wrong form", func(m *adminkit.Manifest) {
			m.Resources[0].Actions = append(m.Resources[0].Actions, adminkit.Action{
				Key: "reorder", Name: adminkit.T("調整順序", "Reorder"), Permission: "posts.moderate", Scope: adminkit.ScopeCollection,
				Form: []adminkit.Input{{Key: "ids", Name: adminkit.T("順序", "Order"), Type: adminkit.InputText, Required: true}},
			})
			m.Resources[0].List.ReorderAction = "reorder"
		}, `must have a single required tags input named "ids"`},
		{"nav parent unknown", func(m *adminkit.Manifest) {
			m.Resources[1].Hidden = false
			m.Resources[1].Nav = &adminkit.Nav{Parent: "nope"}
		}, `unknown resource "nope"`},
		{"nav parent self", func(m *adminkit.Manifest) {
			m.Resources[0].Nav = &adminkit.Nav{Parent: "posts"}
		}, `cannot reference itself`},
		{"nav parent hidden", func(m *adminkit.Manifest) {
			m.Resources[1].Hidden = true
			m.Resources[1].Nav = &adminkit.Nav{Parent: "posts"}
		}, `hidden resources cannot have nav.parent`},
		{"nav parent chain", func(m *adminkit.Manifest) {
			m.Resources[1].Hidden = false
			m.Resources[1].Nav = &adminkit.Nav{Parent: "posts"}
			m.Resources = append(m.Resources, adminkit.Resource{
				Key: "third", Name: adminkit.T("三", "Third"), Permission: "posts.view",
				Nav:  &adminkit.Nav{Parent: "comments"},
				List: adminkit.ListView{Columns: []adminkit.Field{{Key: "id", Name: adminkit.T("ID", "ID"), Type: adminkit.TypeCode}}},
			})
		}, `cannot itself have a parent`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := sampleManifest(t)
			tc.mutate(&m)
			ps := m.Validate()
			if !strings.Contains(strings.Join(ps, "\n"), tc.want) {
				t.Fatalf("want a problem containing %q, got %v", tc.want, ps)
			}
		})
	}
}

func TestReorderActionValid(t *testing.T) {
	m := sampleManifest(t)
	m.Resources[0].Nav = &adminkit.Nav{Group: adminkit.TP("內容", "Content"), Order: 1, Tab: adminkit.TP("文章", "Posts")}
	m.Resources[1].Hidden = false
	m.Resources[1].Nav = &adminkit.Nav{Parent: "posts", Order: 2, Tab: adminkit.TP("留言", "Comments")}
	m.Resources[1].List.Summary = []adminkit.Field{
		{Key: "total_comments", Name: adminkit.T("總留言數", "Total comments"), Type: adminkit.TypeNumber},
	}
	m.Resources[0].Actions = append(m.Resources[0].Actions, adminkit.Action{
		Key:        "reorder",
		Name:       adminkit.T("調整順序", "Reorder"),
		Permission: "posts.moderate",
		Scope:      adminkit.ScopeCollection,
		Form:       []adminkit.Input{{Key: "ids", Name: adminkit.T("順序", "Order"), Type: adminkit.InputTags, Required: true}},
	})
	m.Resources[0].List.ReorderAction = "reorder"
	if ps := m.Validate(); len(ps) > 0 {
		t.Fatalf("valid reorder_action: %v", ps)
	}
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	var back adminkit.Manifest
	if err := json.Unmarshal(b, &back); err != nil {
		t.Fatal(err)
	}
	if back.Resources[0].List.ReorderAction != "reorder" {
		t.Fatalf("round trip reorder_action = %q", back.Resources[0].List.ReorderAction)
	}
	if ps := back.Validate(); len(ps) > 0 {
		t.Fatalf("round trip validate: %v", ps)
	}
}

const sampleManifestJSON = `{
  "contract": 1,
  "app": {
    "key": "demo",
    "name": {
      "zh-HK": "示範 App",
      "en": "Demo app"
    },
    "sso_client_id": "demo-app"
  },
  "permissions": [
    {
      "key": "users.view",
      "name": {
        "zh-HK": "查看用戶",
        "en": "View users"
      },
      "group": {
        "zh-HK": "用戶",
        "en": "Users"
      }
    },
    {
      "key": "users.manage",
      "name": {
        "zh-HK": "管理用戶",
        "en": "Manage users"
      },
      "group": {
        "zh-HK": "用戶",
        "en": "Users"
      }
    },
    {
      "key": "restrictions.manage",
      "name": {
        "zh-HK": "設定 App 內限制",
        "en": "Manage restrictions"
      },
      "group": {
        "zh-HK": "用戶",
        "en": "Users"
      }
    },
    {
      "key": "roles.manage",
      "name": {
        "zh-HK": "指派 App 內角色",
        "en": "Manage roles"
      },
      "group": {
        "zh-HK": "用戶",
        "en": "Users"
      }
    },
    {
      "key": "posts.view",
      "name": {
        "zh-HK": "查看文章",
        "en": "View posts"
      },
      "group": {
        "zh-HK": "文章",
        "en": "Posts"
      }
    },
    {
      "key": "posts.moderate",
      "name": {
        "zh-HK": "審核文章",
        "en": "Moderate posts"
      },
      "group": {
        "zh-HK": "文章",
        "en": "Posts"
      }
    },
    {
      "key": "posts.delete",
      "name": {
        "zh-HK": "刪除文章",
        "en": "Delete posts"
      },
      "group": {
        "zh-HK": "文章",
        "en": "Posts"
      }
    },
    {
      "key": "notes.view",
      "name": {
        "zh-HK": "查看用戶的私人筆記",
        "en": "View users' private notes"
      },
      "description": {
        "zh-HK": "可查看用戶的私人筆記內容。每次查看都會記錄。",
        "en": "Shows the content of users' private notes. Every view is recorded."
      },
      "private": true
    },
    {
      "key": "settings.manage",
      "name": {
        "zh-HK": "管理設定",
        "en": "Manage settings"
      }
    },
    {
      "key": "users.edit",
      "name": {
        "zh-HK": "修改用戶資料",
        "en": "Edit user data"
      },
      "description": {
        "zh-HK": "只限此應用程式保存的資料。Infinverse 帳戶的資料在 SSO 修改。",
        "en": "Only data kept by this app. Infinverse account data is changed in the SSO."
      },
      "group": {
        "zh-HK": "用戶",
        "en": "Users"
      }
    },
    {
      "key": "analytics.view",
      "name": {
        "zh-HK": "查看數據分析",
        "en": "View analytics"
      },
      "group": {
        "zh-HK": "營運",
        "en": "Operations"
      }
    },
    {
      "key": "announcements.manage",
      "name": {
        "zh-HK": "管理公告與應用程式內訊息",
        "en": "Manage announcements and in-app messages"
      },
      "group": {
        "zh-HK": "營運",
        "en": "Operations"
      }
    },
    {
      "key": "control.manage",
      "name": {
        "zh-HK": "管理功能開關、版本要求與維護模式",
        "en": "Manage features, version requirements and maintenance mode"
      },
      "group": {
        "zh-HK": "營運",
        "en": "Operations"
      }
    }
  ],
  "user": {
    "list_columns": [
      {
        "key": "nickname",
        "name": {
          "zh-HK": "暱稱",
          "en": "Nickname"
        },
        "type": "text"
      },
      {
        "key": "email",
        "name": {
          "zh-HK": "電郵地址",
          "en": "Email address"
        },
        "type": "text"
      },
      {
        "key": "status",
        "name": {
          "zh-HK": "狀態",
          "en": "Status"
        },
        "type": "enum",
        "options": [
          {
            "value": "active",
            "name": {
              "zh-HK": "使用中",
              "en": "Active"
            },
            "tone": "success"
          },
          {
            "value": "new",
            "name": {
              "zh-HK": "新用戶",
              "en": "New"
            },
            "tone": "info"
          }
        ]
      }
    ],
    "fields": [
      {
        "key": "nickname",
        "name": {
          "zh-HK": "暱稱",
          "en": "Nickname"
        },
        "type": "text"
      },
      {
        "key": "email",
        "name": {
          "zh-HK": "電郵地址",
          "en": "Email address"
        },
        "type": "text"
      },
      {
        "key": "created_at",
        "name": {
          "zh-HK": "註冊時間",
          "en": "Registered"
        },
        "type": "datetime"
      },
      {
        "key": "sessions",
        "name": {
          "zh-HK": "登入裝置",
          "en": "Signed-in devices"
        },
        "type": "number"
      },
      {
        "key": "account",
        "name": {
          "zh-HK": "帳戶",
          "en": "Account"
        },
        "type": "enum",
        "options": [
          {
            "value": "sso",
            "name": {
              "zh-HK": "Infinverse 帳戶",
              "en": "Infinverse account"
            },
            "tone": "success"
          },
          {
            "value": "local",
            "name": {
              "zh-HK": "沒有 Infinverse 帳戶的舊用戶",
              "en": "Legacy user without an Infinverse account"
            },
            "tone": "neutral"
          }
        ]
      },
      {
        "key": "bio",
        "name": {
          "zh-HK": "個人簡介",
          "en": "About"
        },
        "type": "longtext"
      },
      {
        "key": "last_active",
        "name": {
          "zh-HK": "最後使用",
          "en": "Last active"
        },
        "type": "datetime"
      },
      {
        "key": "active_days",
        "name": {
          "zh-HK": "過去 30 日使用日數",
          "en": "Days active in the last 30 days"
        },
        "type": "number"
      }
    ],
    "sections": [
      {
        "type": "list",
        "key": "posts",
        "name": {
          "zh-HK": "文章",
          "en": "Posts"
        },
        "resource": "posts",
        "filter": {
          "author": "{ref}"
        },
        "permission": "posts.view"
      },
      {
        "type": "table",
        "key": "devices",
        "name": {
          "zh-HK": "裝置",
          "en": "Devices"
        },
        "columns": [
          {
            "key": "device",
            "name": {
              "zh-HK": "裝置",
              "en": "Device"
            },
            "type": "text"
          },
          {
            "key": "last_seen",
            "name": {
              "zh-HK": "最後使用",
              "en": "Last used"
            },
            "type": "datetime"
          }
        ],
        "row_key": "id",
        "actions": [
          {
            "key": "sign_out",
            "name": {
              "zh-HK": "登出此裝置",
              "en": "Sign out of this device"
            },
            "permission": "users.manage",
            "scope": "row",
            "confirm": {
              "zh-HK": "用戶在此裝置會被登出。",
              "en": "The user will be signed out on this device."
            }
          }
        ]
      },
      {
        "type": "list",
        "key": "notes",
        "name": {
          "zh-HK": "私人筆記",
          "en": "Private notes"
        },
        "resource": "notes",
        "filter": {
          "owner": "{ref}"
        },
        "permission": "notes.view"
      },
      {
        "type": "list",
        "key": "activity",
        "name": {
          "zh-HK": "操作紀錄",
          "en": "Activity"
        },
        "resource": "activity",
        "filter": {
          "user": "{ref}"
        }
      }
    ],
    "actions": [
      {
        "key": "logout_all",
        "name": {
          "zh-HK": "登出所有裝置",
          "en": "Sign out of all devices"
        },
        "permission": "users.manage",
        "scope": "both",
        "confirm": {
          "zh-HK": "用戶在此 App 的所有裝置都會被登出。",
          "en": "The user will be signed out of this app on all devices."
        }
      },
      {
        "key": "delete_data",
        "name": {
          "zh-HK": "刪除此 App 的資料",
          "en": "Delete data in this app"
        },
        "permission": "users.manage",
        "tone": "danger",
        "confirm": {
          "zh-HK": "用戶在此 App 的所有資料都會被刪除，此操作無法還原。Infinverse 帳戶不受影響。",
          "en": "All of the user's data in this app will be deleted. This cannot be undone. The Infinverse account is not affected."
        },
        "reason": "required",
        "step_up": true
      },
      {
        "key": "edit_profile",
        "name": {
          "zh-HK": "修改個人簡介",
          "en": "Edit about"
        },
        "permission": "users.edit",
        "reason": "optional",
        "form": [
          {
            "key": "bio",
            "name": {
              "zh-HK": "個人簡介",
              "en": "About"
            },
            "type": "longtext",
            "max_length": 200,
            "default_from": "bio"
          }
        ]
      },
      {
        "key": "edit_nickname",
        "name": {
          "zh-HK": "修改暱稱",
          "en": "Edit nickname"
        },
        "permission": "users.edit",
        "when": {
          "account": [
            "local"
          ]
        },
        "reason": "optional",
        "form": [
          {
            "key": "nickname",
            "name": {
              "zh-HK": "暱稱",
              "en": "Nickname"
            },
            "type": "text",
            "required": true,
            "max_length": 30,
            "default_from": "nickname",
            "help": {
              "zh-HK": "此用戶沒有 Infinverse 帳戶，暱稱由此應用程式保存。",
              "en": "This user has no Infinverse account, so the nickname is kept by this app."
            }
          }
        ]
      },
      {
        "key": "message",
        "name": {
          "zh-HK": "發送應用程式內訊息",
          "en": "Send in-app message"
        },
        "permission": "announcements.manage",
        "scope": "both",
        "form": [
          {
            "key": "title_zh",
            "name": {
              "zh-HK": "繁體中文標題",
              "en": "Title in Traditional Chinese"
            },
            "type": "text",
            "required": true,
            "max_length": 60
          },
          {
            "key": "title_en",
            "name": {
              "zh-HK": "英文標題",
              "en": "Title in English"
            },
            "type": "text",
            "required": true,
            "max_length": 60
          },
          {
            "key": "body_zh",
            "name": {
              "zh-HK": "繁體中文內容",
              "en": "Content in Traditional Chinese"
            },
            "type": "longtext",
            "required": true,
            "max_length": 1000
          },
          {
            "key": "body_en",
            "name": {
              "zh-HK": "英文內容",
              "en": "Content in English"
            },
            "type": "longtext",
            "required": true,
            "max_length": 1000
          },
          {
            "key": "ends_at",
            "name": {
              "zh-HK": "結束時間",
              "en": "Ends"
            },
            "type": "datetime",
            "help": {
              "zh-HK": "留空表示 30 日後結束。",
              "en": "Leave empty to end it after 30 days."
            }
          }
        ]
      }
    ]
  },
  "resources": [
    {
      "key": "posts",
      "name": {
        "zh-HK": "文章",
        "en": "Posts"
      },
      "nav": {
        "group": {
          "zh-HK": "內容",
          "en": "Content"
        },
        "order": 1
      },
      "permission": "posts.view",
      "title_field": "title",
      "list": {
        "columns": [
          {
            "key": "title",
            "name": {
              "zh-HK": "標題",
              "en": "Title"
            },
            "type": "text",
            "width": "l"
          },
          {
            "key": "author",
            "name": {
              "zh-HK": "作者",
              "en": "Author"
            },
            "type": "user"
          },
          {
            "key": "status",
            "name": {
              "zh-HK": "狀態",
              "en": "Status"
            },
            "type": "enum",
            "options": [
              {
                "value": "pending",
                "name": {
                  "zh-HK": "待審核",
                  "en": "Pending"
                },
                "tone": "warning"
              },
              {
                "value": "approved",
                "name": {
                  "zh-HK": "已批准",
                  "en": "Approved"
                },
                "tone": "success"
              },
              {
                "value": "rejected",
                "name": {
                  "zh-HK": "已拒絕",
                  "en": "Rejected"
                },
                "tone": "danger"
              }
            ]
          },
          {
            "key": "category",
            "name": {
              "zh-HK": "分類",
              "en": "Category"
            },
            "type": "enum",
            "options": [
              {
                "value": "travel",
                "name": {
                  "zh-HK": "旅行",
                  "en": "Travel"
                }
              },
              {
                "value": "work",
                "name": {
                  "zh-HK": "工作",
                  "en": "Work"
                }
              },
              {
                "value": "home",
                "name": {
                  "zh-HK": "家居",
                  "en": "Home"
                }
              }
            ]
          },
          {
            "key": "likes",
            "name": {
              "zh-HK": "讚好",
              "en": "Likes"
            },
            "type": "number"
          },
          {
            "key": "created_at",
            "name": {
              "zh-HK": "建立時間",
              "en": "Created"
            },
            "type": "datetime"
          }
        ],
        "filters": [
          {
            "key": "status",
            "type": "enum",
            "options_from": "status"
          },
          {
            "key": "category",
            "name": {
              "zh-HK": "分類",
              "en": "Category"
            },
            "type": "enum",
            "options": [
              {
                "value": "travel",
                "name": {
                  "zh-HK": "旅行",
                  "en": "Travel"
                }
              },
              {
                "value": "work",
                "name": {
                  "zh-HK": "工作",
                  "en": "Work"
                }
              },
              {
                "value": "home",
                "name": {
                  "zh-HK": "家居",
                  "en": "Home"
                }
              }
            ]
          },
          {
            "key": "has_comments",
            "name": {
              "zh-HK": "有留言",
              "en": "Has comments"
            },
            "type": "boolean"
          },
          {
            "key": "created",
            "name": {
              "zh-HK": "建立時間",
              "en": "Created"
            },
            "type": "date_range"
          },
          {
            "key": "author",
            "name": {
              "zh-HK": "作者",
              "en": "Author"
            },
            "type": "user",
            "hidden": true
          }
        ],
        "search": true,
        "sorts": [
          {
            "key": "newest",
            "name": {
              "zh-HK": "最新",
              "en": "Newest"
            }
          },
          {
            "key": "most_liked",
            "name": {
              "zh-HK": "最多讚好",
              "en": "Most liked"
            }
          }
        ],
        "defaults": {
          "status": "pending"
        }
      },
      "detail": {
        "sections": [
          {
            "type": "fields",
            "key": "info",
            "fields": [
              {
                "key": "tags",
                "name": {
                  "zh-HK": "標籤",
                  "en": "Tags"
                },
                "type": "tags"
              },
              {
                "key": "price",
                "name": {
                  "zh-HK": "價格",
                  "en": "Price"
                },
                "type": "money"
              },
              {
                "key": "published",
                "name": {
                  "zh-HK": "已發佈",
                  "en": "Published"
                },
                "type": "boolean"
              },
              {
                "key": "published_on",
                "name": {
                  "zh-HK": "發佈日期",
                  "en": "Published on"
                },
                "type": "date"
              },
              {
                "key": "link",
                "name": {
                  "zh-HK": "連結",
                  "en": "Link"
                },
                "type": "url"
              },
              {
                "key": "id_code",
                "name": {
                  "zh-HK": "文章 ID",
                  "en": "Post ID"
                },
                "type": "code"
              },
              {
                "key": "cover",
                "name": {
                  "zh-HK": "封面",
                  "en": "Cover"
                },
                "type": "image"
              },
              {
                "key": "related",
                "name": {
                  "zh-HK": "相關文章",
                  "en": "Related post"
                },
                "type": "ref"
              },
              {
                "key": "meta",
                "name": {
                  "zh-HK": "其他資料",
                  "en": "Metadata"
                },
                "type": "json"
              },
              {
                "key": "ratings",
                "name": {
                  "zh-HK": "評分",
                  "en": "Ratings"
                },
                "type": "json"
              }
            ]
          },
          {
            "type": "text",
            "key": "body",
            "name": {
              "zh-HK": "內容",
              "en": "Content"
            },
            "field": "body"
          },
          {
            "type": "table",
            "key": "links",
            "name": {
              "zh-HK": "連結",
              "en": "Links"
            },
            "columns": [
              {
                "key": "kind",
                "name": {
                  "zh-HK": "類型",
                  "en": "Type"
                },
                "type": "enum",
                "options": [
                  {
                    "value": "source",
                    "name": {
                      "zh-HK": "資料來源",
                      "en": "Source"
                    }
                  },
                  {
                    "value": "related",
                    "name": {
                      "zh-HK": "延伸閱讀",
                      "en": "Further reading"
                    }
                  },
                  {
                    "value": "video",
                    "name": {
                      "zh-HK": "影片",
                      "en": "Video"
                    }
                  }
                ]
              },
              {
                "key": "url",
                "name": {
                  "zh-HK": "網址",
                  "en": "URL"
                },
                "type": "url",
                "width": "l"
              }
            ],
            "row_key": "id",
            "actions": [
              {
                "key": "add_link",
                "name": {
                  "zh-HK": "新增連結",
                  "en": "Add link"
                },
                "permission": "posts.moderate",
                "scope": "section",
                "form": [
                  {
                    "key": "kind",
                    "name": {
                      "zh-HK": "類型",
                      "en": "Type"
                    },
                    "type": "enum",
                    "required": true,
                    "options_from": "kinds"
                  },
                  {
                    "key": "url",
                    "name": {
                      "zh-HK": "網址",
                      "en": "URL"
                    },
                    "type": "text",
                    "required": true,
                    "max_length": 500,
                    "help": {
                      "zh-HK": "必須以 https:// 開頭。",
                      "en": "Must start with https://."
                    }
                  }
                ]
              },
              {
                "key": "edit_link",
                "name": {
                  "zh-HK": "修改",
                  "en": "Edit"
                },
                "permission": "posts.moderate",
                "scope": "row",
                "form": [
                  {
                    "key": "kind",
                    "name": {
                      "zh-HK": "類型",
                      "en": "Type"
                    },
                    "type": "enum",
                    "required": true,
                    "default_from": "kind",
                    "options_from": "kinds"
                  },
                  {
                    "key": "url",
                    "name": {
                      "zh-HK": "網址",
                      "en": "URL"
                    },
                    "type": "text",
                    "required": true,
                    "max_length": 500,
                    "default_from": "url",
                    "help": {
                      "zh-HK": "必須以 https:// 開頭。",
                      "en": "Must start with https://."
                    }
                  }
                ]
              },
              {
                "key": "remove_link",
                "name": {
                  "zh-HK": "移除",
                  "en": "Remove"
                },
                "permission": "posts.moderate",
                "scope": "row",
                "tone": "danger",
                "confirm": {
                  "zh-HK": "連結會從文章移除。",
                  "en": "The link will be removed from the post."
                }
              }
            ]
          },
          {
            "type": "list",
            "key": "comments",
            "name": {
              "zh-HK": "留言",
              "en": "Comments"
            },
            "resource": "comments",
            "filter": {
              "post": "{id}"
            }
          },
          {
            "type": "timeline",
            "key": "history",
            "name": {
              "zh-HK": "紀錄",
              "en": "History"
            }
          }
        ]
      },
      "actions": [
        {
          "key": "approve",
          "name": {
            "zh-HK": "批准",
            "en": "Approve"
          },
          "permission": "posts.moderate",
          "scope": "both",
          "when": {
            "status": [
              "pending",
              "rejected"
            ]
          },
          "tone": "primary"
        },
        {
          "key": "reject",
          "name": {
            "zh-HK": "拒絕",
            "en": "Reject"
          },
          "permission": "posts.moderate",
          "scope": "both",
          "when": {
            "status": [
              "pending",
              "approved"
            ]
          },
          "tone": "danger",
          "confirm": {
            "zh-HK": "拒絕後，文章不會公開顯示。",
            "en": "The post will no longer be shown publicly."
          },
          "reason": "required",
          "form": [
            {
              "key": "notify",
              "name": {
                "zh-HK": "通知作者",
                "en": "Notify the author"
              },
              "type": "boolean",
              "default": true
            }
          ]
        },
        {
          "key": "edit",
          "name": {
            "zh-HK": "修改分類與標籤",
            "en": "Edit category and tags"
          },
          "permission": "posts.moderate",
          "reason": "optional",
          "form": [
            {
              "key": "category",
              "name": {
                "zh-HK": "分類",
                "en": "Category"
              },
              "type": "enum",
              "required": true,
              "options": [
                {
                  "value": "travel",
                  "name": {
                    "zh-HK": "旅行",
                    "en": "Travel"
                  }
                },
                {
                  "value": "work",
                  "name": {
                    "zh-HK": "工作",
                    "en": "Work"
                  }
                },
                {
                  "value": "home",
                  "name": {
                    "zh-HK": "家居",
                    "en": "Home"
                  }
                }
              ],
              "default_from": "category"
            },
            {
              "key": "tags",
              "name": {
                "zh-HK": "標籤",
                "en": "Tags"
              },
              "type": "tags",
              "max_length": 20,
              "default_from": "tags",
              "help": {
                "zh-HK": "每個標籤最多 20 字。",
                "en": "Each tag can have at most 20 characters."
              }
            }
          ]
        },
        {
          "key": "rate",
          "name": {
            "zh-HK": "評分",
            "en": "Rate"
          },
          "permission": "posts.moderate",
          "when": {
            "status": [
              "approved"
            ]
          },
          "form": [
            {
              "key": "ratings",
              "name": {
                "zh-HK": "評分",
                "en": "Ratings"
              },
              "type": "number_map",
              "options": [
                {
                  "value": "clarity",
                  "name": {
                    "zh-HK": "清晰",
                    "en": "Clarity"
                  }
                },
                {
                  "value": "accuracy",
                  "name": {
                    "zh-HK": "準確",
                    "en": "Accuracy"
                  }
                },
                {
                  "value": "usefulness",
                  "name": {
                    "zh-HK": "實用",
                    "en": "Usefulness"
                  }
                }
              ],
              "min": 0,
              "max": 5,
              "default_from": "ratings",
              "help": {
                "zh-HK": "每項 0 至 5 分，留空表示不評分。",
                "en": "0 to 5 for each. Leave empty to skip."
              }
            }
          ]
        },
        {
          "key": "delete",
          "name": {
            "zh-HK": "刪除",
            "en": "Delete"
          },
          "permission": "posts.delete",
          "tone": "danger",
          "confirm": {
            "zh-HK": "文章會被永久刪除，此操作無法還原。",
            "en": "The post will be permanently deleted. This cannot be undone."
          },
          "reason": "required",
          "step_up": true
        }
      ]
    },
    {
      "key": "comments",
      "name": {
        "zh-HK": "留言",
        "en": "Comments"
      },
      "permission": "posts.view",
      "hidden": true,
      "list": {
        "columns": [
          {
            "key": "author",
            "name": {
              "zh-HK": "作者",
              "en": "Author"
            },
            "type": "user"
          },
          {
            "key": "text",
            "name": {
              "zh-HK": "內容",
              "en": "Text"
            },
            "type": "text",
            "width": "l"
          },
          {
            "key": "created_at",
            "name": {
              "zh-HK": "時間",
              "en": "Time"
            },
            "type": "datetime"
          }
        ],
        "filters": [
          {
            "key": "post",
            "name": {
              "zh-HK": "文章",
              "en": "Post"
            },
            "type": "text",
            "hidden": true
          }
        ]
      }
    },
    {
      "key": "notes",
      "name": {
        "zh-HK": "私人筆記",
        "en": "Private notes"
      },
      "permission": "notes.view",
      "hidden": true,
      "list": {
        "columns": [
          {
            "key": "text",
            "name": {
              "zh-HK": "內容",
              "en": "Text"
            },
            "type": "longtext",
            "width": "l"
          },
          {
            "key": "created_at",
            "name": {
              "zh-HK": "時間",
              "en": "Time"
            },
            "type": "datetime"
          }
        ],
        "filters": [
          {
            "key": "owner",
            "name": {
              "zh-HK": "用戶",
              "en": "User"
            },
            "type": "user",
            "hidden": true
          }
        ]
      }
    },
    {
      "key": "activity",
      "name": {
        "zh-HK": "操作紀錄",
        "en": "Activity"
      },
      "permission": "users.view",
      "hidden": true,
      "list": {
        "columns": [
          {
            "key": "text",
            "name": {
              "zh-HK": "操作",
              "en": "Activity"
            },
            "type": "text",
            "width": "l"
          },
          {
            "key": "at",
            "name": {
              "zh-HK": "時間",
              "en": "Time"
            },
            "type": "datetime"
          }
        ],
        "filters": [
          {
            "key": "user",
            "name": {
              "zh-HK": "用戶",
              "en": "User"
            },
            "type": "user",
            "hidden": true
          }
        ]
      }
    },
    {
      "key": "announcements",
      "name": {
        "zh-HK": "公告",
        "en": "Announcements"
      },
      "nav": {
        "group": {
          "zh-HK": "營運",
          "en": "Operations"
        },
        "order": 50
      },
      "permission": "announcements.manage",
      "title_field": "title_zh",
      "list": {
        "columns": [
          {
            "key": "title_zh",
            "name": {
              "zh-HK": "標題",
              "en": "Title"
            },
            "type": "text",
            "width": "l"
          },
          {
            "key": "status",
            "name": {
              "zh-HK": "狀態",
              "en": "Status"
            },
            "type": "enum",
            "options": [
              {
                "value": "scheduled",
                "name": {
                  "zh-HK": "已排程",
                  "en": "Scheduled"
                },
                "tone": "info"
              },
              {
                "value": "active",
                "name": {
                  "zh-HK": "顯示中",
                  "en": "Showing"
                },
                "tone": "success"
              },
              {
                "value": "ended",
                "name": {
                  "zh-HK": "已結束",
                  "en": "Ended"
                },
                "tone": "neutral"
              }
            ]
          },
          {
            "key": "style",
            "name": {
              "zh-HK": "樣式",
              "en": "Style"
            },
            "type": "enum",
            "options": [
              {
                "value": "banner",
                "name": {
                  "zh-HK": "橫額",
                  "en": "Banner"
                }
              },
              {
                "value": "dialog",
                "name": {
                  "zh-HK": "彈出視窗",
                  "en": "Pop-up"
                }
              }
            ]
          },
          {
            "key": "platform",
            "name": {
              "zh-HK": "平台",
              "en": "Platform"
            },
            "type": "enum",
            "options": [
              {
                "value": "all",
                "name": {
                  "zh-HK": "所有平台",
                  "en": "All platforms"
                }
              },
              {
                "value": "ios",
                "name": {
                  "zh-HK": "只限 iOS",
                  "en": "iOS only"
                }
              },
              {
                "value": "android",
                "name": {
                  "zh-HK": "只限 Android",
                  "en": "Android only"
                }
              }
            ]
          },
          {
            "key": "users",
            "name": {
              "zh-HK": "指定用戶",
              "en": "Specific users"
            },
            "type": "number",
            "width": "s"
          },
          {
            "key": "starts_at",
            "name": {
              "zh-HK": "開始時間",
              "en": "Starts"
            },
            "type": "datetime"
          },
          {
            "key": "ends_at",
            "name": {
              "zh-HK": "結束時間",
              "en": "Ends"
            },
            "type": "datetime"
          }
        ],
        "filters": [
          {
            "key": "status",
            "type": "enum",
            "options_from": "status"
          }
        ],
        "sorts": [
          {
            "key": "newest",
            "name": {
              "zh-HK": "最新",
              "en": "Newest"
            }
          }
        ]
      },
      "detail": {
        "sections": [
          {
            "type": "fields",
            "key": "info",
            "fields": [
              {
                "key": "title_en",
                "name": {
                  "zh-HK": "英文標題",
                  "en": "Title in English"
                },
                "type": "text"
              },
              {
                "key": "dismissible",
                "name": {
                  "zh-HK": "用戶可以關閉",
                  "en": "Users can close it"
                },
                "type": "boolean"
              },
              {
                "key": "link_url",
                "name": {
                  "zh-HK": "連結網址",
                  "en": "Link URL"
                },
                "type": "url"
              },
              {
                "key": "link_label_zh",
                "name": {
                  "zh-HK": "繁體中文連結文字",
                  "en": "Link text in Traditional Chinese"
                },
                "type": "text"
              },
              {
                "key": "link_label_en",
                "name": {
                  "zh-HK": "英文連結文字",
                  "en": "Link text in English"
                },
                "type": "text"
              },
              {
                "key": "min_version",
                "name": {
                  "zh-HK": "最低版本",
                  "en": "Minimum version"
                },
                "type": "text"
              },
              {
                "key": "max_version",
                "name": {
                  "zh-HK": "最高版本",
                  "en": "Maximum version"
                },
                "type": "text"
              },
              {
                "key": "created_by",
                "name": {
                  "zh-HK": "建立者",
                  "en": "Created by"
                },
                "type": "text"
              },
              {
                "key": "updated_at",
                "name": {
                  "zh-HK": "更新時間",
                  "en": "Updated"
                },
                "type": "datetime"
              }
            ]
          },
          {
            "type": "text",
            "key": "body_zh",
            "name": {
              "zh-HK": "繁體中文內容",
              "en": "Content in Traditional Chinese"
            },
            "field": "body_zh"
          },
          {
            "type": "text",
            "key": "body_en",
            "name": {
              "zh-HK": "英文內容",
              "en": "Content in English"
            },
            "field": "body_en"
          }
        ]
      },
      "actions": [
        {
          "key": "create",
          "name": {
            "zh-HK": "新增公告",
            "en": "New announcement"
          },
          "permission": "announcements.manage",
          "scope": "collection",
          "tone": "primary",
          "form": [
            {
              "key": "title_zh",
              "name": {
                "zh-HK": "繁體中文標題",
                "en": "Title in Traditional Chinese"
              },
              "type": "text",
              "required": true,
              "max_length": 60
            },
            {
              "key": "title_en",
              "name": {
                "zh-HK": "英文標題",
                "en": "Title in English"
              },
              "type": "text",
              "required": true,
              "max_length": 60
            },
            {
              "key": "body_zh",
              "name": {
                "zh-HK": "繁體中文內容",
                "en": "Content in Traditional Chinese"
              },
              "type": "longtext",
              "required": true,
              "max_length": 1000
            },
            {
              "key": "body_en",
              "name": {
                "zh-HK": "英文內容",
                "en": "Content in English"
              },
              "type": "longtext",
              "required": true,
              "max_length": 1000
            },
            {
              "key": "style",
              "name": {
                "zh-HK": "樣式",
                "en": "Style"
              },
              "type": "enum",
              "required": true,
              "options": [
                {
                  "value": "banner",
                  "name": {
                    "zh-HK": "橫額",
                    "en": "Banner"
                  }
                },
                {
                  "value": "dialog",
                  "name": {
                    "zh-HK": "彈出視窗",
                    "en": "Pop-up"
                  }
                }
              ],
              "default": "banner",
              "help": {
                "zh-HK": "橫額顯示在主畫面頂部；彈出視窗在打開應用程式時顯示一次。",
                "en": "A banner appears at the top of the home screen. A pop-up appears once when the app opens."
              }
            },
            {
              "key": "dismissible",
              "name": {
                "zh-HK": "用戶可以關閉",
                "en": "Users can close it"
              },
              "type": "boolean",
              "default": true
            },
            {
              "key": "link_url",
              "name": {
                "zh-HK": "連結網址",
                "en": "Link URL"
              },
              "type": "text",
              "max_length": 500,
              "help": {
                "zh-HK": "必須以 https:// 開頭。",
                "en": "Must start with https://."
              }
            },
            {
              "key": "link_label_zh",
              "name": {
                "zh-HK": "繁體中文連結文字",
                "en": "Link text in Traditional Chinese"
              },
              "type": "text",
              "max_length": 30
            },
            {
              "key": "link_label_en",
              "name": {
                "zh-HK": "英文連結文字",
                "en": "Link text in English"
              },
              "type": "text",
              "max_length": 30
            },
            {
              "key": "starts_at",
              "name": {
                "zh-HK": "開始時間",
                "en": "Starts"
              },
              "type": "datetime",
              "help": {
                "zh-HK": "留空表示立即開始。",
                "en": "Leave empty to start now."
              }
            },
            {
              "key": "ends_at",
              "name": {
                "zh-HK": "結束時間",
                "en": "Ends"
              },
              "type": "datetime",
              "help": {
                "zh-HK": "留空表示不會自動結束。",
                "en": "Leave empty to keep showing it."
              }
            },
            {
              "key": "platform",
              "name": {
                "zh-HK": "平台",
                "en": "Platform"
              },
              "type": "enum",
              "required": true,
              "options": [
                {
                  "value": "all",
                  "name": {
                    "zh-HK": "所有平台",
                    "en": "All platforms"
                  }
                },
                {
                  "value": "ios",
                  "name": {
                    "zh-HK": "只限 iOS",
                    "en": "iOS only"
                  }
                },
                {
                  "value": "android",
                  "name": {
                    "zh-HK": "只限 Android",
                    "en": "Android only"
                  }
                }
              ],
              "default": "all"
            },
            {
              "key": "min_version",
              "name": {
                "zh-HK": "最低版本",
                "en": "Minimum version"
              },
              "type": "text",
              "max_length": 20,
              "help": {
                "zh-HK": "例如 2.1.0。只顯示給此版本或以上的應用程式。",
                "en": "For example 2.1.0. Shown only to this version or later."
              }
            },
            {
              "key": "max_version",
              "name": {
                "zh-HK": "最高版本",
                "en": "Maximum version"
              },
              "type": "text",
              "max_length": 20,
              "help": {
                "zh-HK": "只顯示給此版本或以下的應用程式，例如提醒舊版本的用戶更新。",
                "en": "Shown only to this version or earlier, for example to remind users of old versions to update."
              }
            }
          ]
        },
        {
          "key": "edit",
          "name": {
            "zh-HK": "修改",
            "en": "Edit"
          },
          "permission": "announcements.manage",
          "form": [
            {
              "key": "title_zh",
              "name": {
                "zh-HK": "繁體中文標題",
                "en": "Title in Traditional Chinese"
              },
              "type": "text",
              "required": true,
              "max_length": 60,
              "default_from": "title_zh"
            },
            {
              "key": "title_en",
              "name": {
                "zh-HK": "英文標題",
                "en": "Title in English"
              },
              "type": "text",
              "required": true,
              "max_length": 60,
              "default_from": "title_en"
            },
            {
              "key": "body_zh",
              "name": {
                "zh-HK": "繁體中文內容",
                "en": "Content in Traditional Chinese"
              },
              "type": "longtext",
              "required": true,
              "max_length": 1000,
              "default_from": "body_zh"
            },
            {
              "key": "body_en",
              "name": {
                "zh-HK": "英文內容",
                "en": "Content in English"
              },
              "type": "longtext",
              "required": true,
              "max_length": 1000,
              "default_from": "body_en"
            },
            {
              "key": "style",
              "name": {
                "zh-HK": "樣式",
                "en": "Style"
              },
              "type": "enum",
              "required": true,
              "options": [
                {
                  "value": "banner",
                  "name": {
                    "zh-HK": "橫額",
                    "en": "Banner"
                  }
                },
                {
                  "value": "dialog",
                  "name": {
                    "zh-HK": "彈出視窗",
                    "en": "Pop-up"
                  }
                }
              ],
              "default": "banner",
              "default_from": "style",
              "help": {
                "zh-HK": "橫額顯示在主畫面頂部；彈出視窗在打開應用程式時顯示一次。",
                "en": "A banner appears at the top of the home screen. A pop-up appears once when the app opens."
              }
            },
            {
              "key": "dismissible",
              "name": {
                "zh-HK": "用戶可以關閉",
                "en": "Users can close it"
              },
              "type": "boolean",
              "default": true,
              "default_from": "dismissible"
            },
            {
              "key": "link_url",
              "name": {
                "zh-HK": "連結網址",
                "en": "Link URL"
              },
              "type": "text",
              "max_length": 500,
              "default_from": "link_url",
              "help": {
                "zh-HK": "必須以 https:// 開頭。",
                "en": "Must start with https://."
              }
            },
            {
              "key": "link_label_zh",
              "name": {
                "zh-HK": "繁體中文連結文字",
                "en": "Link text in Traditional Chinese"
              },
              "type": "text",
              "max_length": 30,
              "default_from": "link_label_zh"
            },
            {
              "key": "link_label_en",
              "name": {
                "zh-HK": "英文連結文字",
                "en": "Link text in English"
              },
              "type": "text",
              "max_length": 30,
              "default_from": "link_label_en"
            },
            {
              "key": "starts_at",
              "name": {
                "zh-HK": "開始時間",
                "en": "Starts"
              },
              "type": "datetime",
              "default_from": "starts_at",
              "help": {
                "zh-HK": "留空表示立即開始。",
                "en": "Leave empty to start now."
              }
            },
            {
              "key": "ends_at",
              "name": {
                "zh-HK": "結束時間",
                "en": "Ends"
              },
              "type": "datetime",
              "default_from": "ends_at",
              "help": {
                "zh-HK": "留空表示不會自動結束。",
                "en": "Leave empty to keep showing it."
              }
            },
            {
              "key": "platform",
              "name": {
                "zh-HK": "平台",
                "en": "Platform"
              },
              "type": "enum",
              "required": true,
              "options": [
                {
                  "value": "all",
                  "name": {
                    "zh-HK": "所有平台",
                    "en": "All platforms"
                  }
                },
                {
                  "value": "ios",
                  "name": {
                    "zh-HK": "只限 iOS",
                    "en": "iOS only"
                  }
                },
                {
                  "value": "android",
                  "name": {
                    "zh-HK": "只限 Android",
                    "en": "Android only"
                  }
                }
              ],
              "default": "all",
              "default_from": "platform"
            },
            {
              "key": "min_version",
              "name": {
                "zh-HK": "最低版本",
                "en": "Minimum version"
              },
              "type": "text",
              "max_length": 20,
              "default_from": "min_version",
              "help": {
                "zh-HK": "例如 2.1.0。只顯示給此版本或以上的應用程式。",
                "en": "For example 2.1.0. Shown only to this version or later."
              }
            },
            {
              "key": "max_version",
              "name": {
                "zh-HK": "最高版本",
                "en": "Maximum version"
              },
              "type": "text",
              "max_length": 20,
              "default_from": "max_version",
              "help": {
                "zh-HK": "只顯示給此版本或以下的應用程式，例如提醒舊版本的用戶更新。",
                "en": "Shown only to this version or earlier, for example to remind users of old versions to update."
              }
            }
          ]
        },
        {
          "key": "end",
          "name": {
            "zh-HK": "立即結束",
            "en": "End now"
          },
          "permission": "announcements.manage",
          "when": {
            "status": [
              "scheduled",
              "active"
            ]
          },
          "confirm": {
            "zh-HK": "公告會立即從應用程式移除。",
            "en": "The announcement will be removed from the app now."
          }
        },
        {
          "key": "delete",
          "name": {
            "zh-HK": "刪除",
            "en": "Delete"
          },
          "permission": "announcements.manage",
          "tone": "danger",
          "confirm": {
            "zh-HK": "公告會從應用程式與此列表移除，此操作無法還原。",
            "en": "The announcement will be removed from the app and from this list. This cannot be undone."
          }
        }
      ]
    }
  ],
  "restrictions": [
    {
      "key": "app",
      "name": {
        "zh-HK": "禁止使用示範 App",
        "en": "Blocked from the demo app"
      }
    },
    {
      "key": "posting",
      "name": {
        "zh-HK": "禁止發佈文章",
        "en": "Cannot publish posts"
      },
      "description": {
        "zh-HK": "用戶仍可閱讀文章。",
        "en": "The user can still read posts."
      }
    }
  ],
  "roles": [
    {
      "key": "moderator",
      "name": {
        "zh-HK": "文章審核員",
        "en": "Post moderator"
      },
      "description": {
        "zh-HK": "可在 App 內審核文章。",
        "en": "Can moderate posts in the app."
      }
    }
  ],
  "settings": [
    {
      "key": "general",
      "name": {
        "zh-HK": "一般設定",
        "en": "General settings"
      },
      "permission": "settings.manage",
      "step_up": true,
      "fields": [
        {
          "key": "welcome",
          "name": {
            "zh-HK": "歡迎訊息",
            "en": "Welcome message"
          },
          "type": "longtext",
          "max_length": 200
        },
        {
          "key": "max_posts",
          "name": {
            "zh-HK": "每日發佈上限",
            "en": "Daily post limit"
          },
          "type": "number",
          "required": true,
          "min": 1,
          "max": 100
        },
        {
          "key": "mode",
          "name": {
            "zh-HK": "模式",
            "en": "Mode"
          },
          "type": "enum",
          "options": [
            {
              "value": "normal",
              "name": {
                "zh-HK": "一般",
                "en": "Normal"
              }
            },
            {
              "value": "strict",
              "name": {
                "zh-HK": "嚴格",
                "en": "Strict"
              }
            }
          ]
        },
        {
          "key": "enabled",
          "name": {
            "zh-HK": "啟用發佈",
            "en": "Publishing enabled"
          },
          "type": "boolean"
        },
        {
          "key": "api_key",
          "name": {
            "zh-HK": "API Key",
            "en": "API key"
          },
          "type": "text",
          "secret": true
        }
      ]
    },
    {
      "key": "features",
      "name": {
        "zh-HK": "功能開關",
        "en": "Features"
      },
      "description": {
        "zh-HK": "關閉的功能會在應用程式內隱藏或停用，伺服器也會拒絕相關的要求。修改後一分鐘內生效。",
        "en": "Turned-off features are hidden or disabled in the app, and the server rejects related requests. Changes take effect within a minute."
      },
      "permission": "control.manage",
      "fields": [
        {
          "key": "posting",
          "name": {
            "zh-HK": "發佈文章",
            "en": "Publishing posts"
          },
          "type": "boolean",
          "help": {
            "zh-HK": "關閉後，用戶不能發佈新文章。",
            "en": "When off, users cannot publish new posts."
          }
        },
        {
          "key": "comments",
          "name": {
            "zh-HK": "留言",
            "en": "Comments"
          },
          "type": "boolean"
        }
      ]
    },
    {
      "key": "versions",
      "name": {
        "zh-HK": "版本要求",
        "en": "Version requirements"
      },
      "description": {
        "zh-HK": "低於最低版本的應用程式必須更新才能使用；低於最新版本時提示更新。沒有附上版本的舊版應用程式不受影響。",
        "en": "Apps below the minimum version must update before use. Apps below the latest version are prompted to update. Old apps that do not report a version are not affected."
      },
      "permission": "control.manage",
      "fields": [
        {
          "key": "ios_min",
          "name": {
            "zh-HK": "iOS 最低版本",
            "en": "iOS minimum version"
          },
          "type": "text",
          "max_length": 20
        },
        {
          "key": "ios_latest",
          "name": {
            "zh-HK": "iOS 最新版本",
            "en": "iOS latest version"
          },
          "type": "text",
          "max_length": 20
        },
        {
          "key": "ios_url",
          "name": {
            "zh-HK": "App Store 網址",
            "en": "App Store URL"
          },
          "type": "text",
          "max_length": 500
        },
        {
          "key": "android_min",
          "name": {
            "zh-HK": "Android 最低版本",
            "en": "Android minimum version"
          },
          "type": "text",
          "max_length": 20
        },
        {
          "key": "android_latest",
          "name": {
            "zh-HK": "Android 最新版本",
            "en": "Android latest version"
          },
          "type": "text",
          "max_length": 20
        },
        {
          "key": "android_url",
          "name": {
            "zh-HK": "Google Play 網址",
            "en": "Google Play URL"
          },
          "type": "text",
          "max_length": 500
        },
        {
          "key": "message_zh",
          "name": {
            "zh-HK": "繁體中文更新訊息",
            "en": "Update message in Traditional Chinese"
          },
          "type": "longtext",
          "max_length": 300,
          "help": {
            "zh-HK": "留空時顯示「請更新至最新版本以繼續使用。」",
            "en": "If empty, “Update to the latest version to continue.” is shown."
          }
        },
        {
          "key": "message_en",
          "name": {
            "zh-HK": "英文更新訊息",
            "en": "Update message in English"
          },
          "type": "longtext",
          "max_length": 300
        }
      ]
    },
    {
      "key": "maintenance",
      "name": {
        "zh-HK": "維護模式",
        "en": "Maintenance mode"
      },
      "description": {
        "zh-HK": "開啟後，應用程式顯示維護訊息，用戶不能使用；營運後台不受影響。",
        "en": "When on, the app shows the maintenance message and cannot be used. The Console is not affected."
      },
      "permission": "control.manage",
      "step_up": true,
      "fields": [
        {
          "key": "enabled",
          "name": {
            "zh-HK": "開啟維護模式",
            "en": "Maintenance mode on"
          },
          "type": "boolean"
        },
        {
          "key": "message_zh",
          "name": {
            "zh-HK": "繁體中文維護訊息",
            "en": "Maintenance message in Traditional Chinese"
          },
          "type": "longtext",
          "max_length": 300,
          "help": {
            "zh-HK": "留空時顯示「系統正在維護，請稍後再試。」",
            "en": "If empty, “The service is under maintenance. Try again later.” is shown."
          }
        },
        {
          "key": "message_en",
          "name": {
            "zh-HK": "英文維護訊息",
            "en": "Maintenance message in English"
          },
          "type": "longtext",
          "max_length": 300
        }
      ]
    }
  ],
  "summary": [
    {
      "key": "pending_posts",
      "name": {
        "zh-HK": "待審核文章",
        "en": "Pending posts"
      },
      "permission": "posts.view",
      "tone": "warning",
      "notify": true,
      "link": {
        "resource": "posts",
        "filters": {
          "status": "pending"
        }
      }
    },
    {
      "key": "users_total",
      "name": {
        "zh-HK": "用戶總數",
        "en": "Users"
      },
      "permission": "users.view"
    }
  ],
  "analytics": {
    "active": true,
    "metrics": [
      {
        "key": "posts_created",
        "name": {
          "zh-HK": "新文章",
          "en": "New posts"
        },
        "description": {
          "zh-HK": "每期建立的文章數目。",
          "en": "Posts created in each period."
        },
        "permission": "posts.view",
        "chart": "bar"
      }
    ]
  }
}`

func sampleManifest(t *testing.T) adminkit.Manifest {
	t.Helper()
	var m adminkit.Manifest
	if err := json.Unmarshal([]byte(sampleManifestJSON), &m); err != nil {
		t.Fatal(err)
	}
	return m
}
