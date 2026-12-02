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

// MailCodeMailbox holds the schema definition for imported mail code mailboxes.
type MailCodeMailbox struct {
	ent.Schema
}

func (MailCodeMailbox) Annotations() []schema.Annotation {
	return []schema.Annotation{
		entsql.Annotation{Table: "mail_code_mailboxes"},
	}
}

func (MailCodeMailbox) Mixin() []ent.Mixin {
	return []ent.Mixin{
		mixins.TimeMixin{},
		mixins.SoftDeleteMixin{},
	}
}

func (MailCodeMailbox) Fields() []ent.Field {
	return []ent.Field{
		field.Int64("provider_id"),
		field.String("email").
			MaxLen(255).
			NotEmpty(),
		field.String("mailbox").
			MaxLen(255).
			NotEmpty(),
		field.String("status").
			MaxLen(20).
			Default("active"),
		field.String("notes").
			Optional().
			Nillable().
			SchemaType(map[string]string{dialect.Postgres: "text"}),
		field.Int64("bound_account_id").
			Optional().
			Nillable(),
		field.Time("last_seen_at").
			Optional().
			Nillable().
			SchemaType(map[string]string{dialect.Postgres: "timestamptz"}),
		field.JSON("credentials", map[string]any{}).
			Default(func() map[string]any { return map[string]any{} }).
			Sensitive().
			SchemaType(map[string]string{dialect.Postgres: "jsonb"}),
		field.JSON("metadata", map[string]any{}).
			Default(func() map[string]any { return map[string]any{} }).
			SchemaType(map[string]string{dialect.Postgres: "jsonb"}),
	}
}

func (MailCodeMailbox) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("provider", MailCodeProvider.Type).
			Ref("mailboxes").
			Field("provider_id").
			Unique().
			Required(),
	}
}

func (MailCodeMailbox) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("provider_id"),
		index.Fields("status"),
		index.Fields("provider_id", "email").
			Unique().
			Annotations(entsql.IndexWhere("deleted_at IS NULL")),
		index.Fields("provider_id", "mailbox").
			Unique().
			Annotations(entsql.IndexWhere("deleted_at IS NULL")),
		index.Fields("bound_account_id").
			Unique().
			Annotations(entsql.IndexWhere("deleted_at IS NULL AND bound_account_id IS NOT NULL")),
		index.Fields("deleted_at"),
	}
}
