package schema

import (
	"github.com/Wei-Shaw/sub2api/ent/schema/mixins"

	"entgo.io/ent"
	"entgo.io/ent/dialect"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// MailCodeProvider holds the schema definition for mail code providers.
type MailCodeProvider struct {
	ent.Schema
}

func (MailCodeProvider) Annotations() []schema.Annotation {
	return []schema.Annotation{
		entsql.Annotation{Table: "mail_code_providers"},
	}
}

func (MailCodeProvider) Mixin() []ent.Mixin {
	return []ent.Mixin{
		mixins.TimeMixin{},
		mixins.SoftDeleteMixin{},
	}
}

func (MailCodeProvider) Fields() []ent.Field {
	return []ent.Field{
		field.String("name").
			MaxLen(100).
			NotEmpty(),
		field.String("type").
			MaxLen(50).
			NotEmpty(),
		field.Bool("enabled").
			Default(true),
		field.Bool("is_default").
			Default(false),
		field.JSON("config", map[string]any{}).
			Default(func() map[string]any { return map[string]any{} }).
			SchemaType(map[string]string{dialect.Postgres: "jsonb"}),
	}
}

func (MailCodeProvider) Edges() []ent.Edge {
	return []ent.Edge{
		edge.To("mailboxes", MailCodeMailbox.Type),
	}
}

func (MailCodeProvider) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("type"),
		index.Fields("enabled"),
		index.Fields("is_default").
			Unique().
			Annotations(entsql.IndexWhere("deleted_at IS NULL AND is_default")),
		index.Fields("deleted_at"),
	}
}
