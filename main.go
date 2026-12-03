package main

import (
	"context"
	"fmt"
	"net/http"
	"os"
	_ "time/tzdata"

	"github.com/Kaese72/authentication/usertoken"
	"github.com/Kaese72/huemie-lib/health"
	log "github.com/Kaese72/huemie-lib/logging"
	"github.com/Kaese72/huemie-lib/telemetry"
	"github.com/Kaese72/ittt-orchestrator/internal/config"
	"github.com/Kaese72/ittt-orchestrator/internal/devicestore"
	"github.com/Kaese72/ittt-orchestrator/internal/events"
	"github.com/Kaese72/ittt-orchestrator/internal/orchestrator"
	"github.com/Kaese72/ittt-orchestrator/internal/persistence/mariadb"
	"github.com/Kaese72/ittt-orchestrator/internal/restwebapp"
	"github.com/Kaese72/ittt-orchestrator/internal/scheduler"
	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humamux"
	"github.com/gorilla/mux"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintf(os.Stderr, "usage: ittt-orchestrator <command>\n\ncommands:\n  api         Run the REST API server\n  rule-state  Run the rule scheduling state manager\n")
		os.Exit(1)
	}

	// One service name per mode: they are separate workloads with separate
	// responsibilities, and show up as separate nodes in the trace graph.
	shutdownTelemetry := telemetry.Setup(context.Background(), "ittt-orchestrator-"+os.Args[1])
	defer shutdownTelemetry(context.Background())

	if err := config.Loaded.Validate(); err != nil {
		log.Error(err.Error(), map[string]interface{}{})
		os.Exit(1)
	}

	switch os.Args[1] {
	case "api":
		runAPI()
	case "rule-state":
		runRuleState()
	default:
		fmt.Fprintf(os.Stderr, "unknown command: %s\n", os.Args[1])
		os.Exit(1)
	}
}

// runAPI starts the REST API server. It only serves HTTP and publishes rule events;
// it does not evaluate rules or trigger actions.
func runAPI() {
	db, err := mariadb.NewMariadbPersistence(config.Loaded.Database)
	if err != nil {
		log.Error(err.Error(), map[string]interface{}{})
		os.Exit(1)
	}

	// Probes on their own port: /livez never looks at MariaDB (a restart
	// would not bring it back), /readyz does, so the pod leaves its Service
	// while MariaDB is unreachable and returns once it is.
	health.Serve(health.DefaultAddr, map[string]health.Check{"mariadb": db.Ping})

	dsClient := devicestore.NewClient(config.Loaded.DeviceStore.URL)
	evaluator := orchestrator.NewConditionEvaluator(db, dsClient)

	publisher, err := events.NewRuleEventPublisher(config.Loaded.Event.ConnectionString)
	if err != nil {
		log.Error(err.Error(), map[string]interface{}{})
		os.Exit(1)
	}
	defer publisher.Close()

	webapp := restwebapp.NewWebApp(db, evaluator, publisher)

	pubKey, err := usertoken.LoadPublicKeyFromFile(config.Loaded.Auth.RSAPublicKeyPath)
	if err != nil {
		log.Error(err.Error(), map[string]interface{}{})
		os.Exit(1)
	}

	router := mux.NewRouter()
	// API tokens are accepted (looked up in the authentication service) only
	// when its internal URL is configured; use tokens always are.
	authOptions := []usertoken.MiddlewareOption{usertoken.SkipPrefixes("/ittt-orchestrator/openapi", "/ittt-orchestrator/docs")}
	if config.Loaded.Auth.InternalURL != "" {
		authOptions = append(authOptions, usertoken.AcceptAPITokens(usertoken.NewIntrospector(config.Loaded.Auth.InternalURL, config.Loaded.Auth.ServiceAccountTokenPath)))
	}
	router.Use(usertoken.NewMiddleware(pubKey, authOptions...))
	humaConfig := huma.DefaultConfig("ittt-orchestrator", "1.0.0")
	humaConfig.OpenAPIPath = "/ittt-orchestrator/openapi"
	humaConfig.DocsPath = "/ittt-orchestrator/docs"
	api := humamux.New(router, humaConfig)

	if err := restwebapp.RegisterRoutes(api, webapp); err != nil {
		log.Error(err.Error(), map[string]interface{}{})
		os.Exit(1)
	}

	log.Info("Starting ittt-orchestrator api on :8080", map[string]interface{}{})
	if err := http.ListenAndServe(":8080", telemetry.Router(router)); err != nil {
		log.Error(err.Error(), map[string]interface{}{})
		os.Exit(1)
	}
}

// runRuleState starts the rule evaluation and scheduling daemon. It consumes both
// device-update events and rule events, evaluates condition trees, and triggers actions.
func runRuleState() {
	db, err := mariadb.NewMariadbPersistence(config.Loaded.Database)
	if err != nil {
		log.Error(err.Error(), map[string]interface{}{})
		os.Exit(1)
	}

	// Probes on their own port: /livez never looks at MariaDB (a restart
	// would not bring it back), /readyz does, so the pod leaves its Service
	// while MariaDB is unreachable and returns once it is.
	health.Serve(health.DefaultAddr, map[string]health.Check{"mariadb": db.Ping})

	dsClient := devicestore.NewClient(config.Loaded.DeviceStore.URL)
	orch := orchestrator.New(db, dsClient)
	sched := scheduler.New(db, orch)

	if err := events.StartConsumer(context.Background(), config.Loaded.Event, sched); err != nil {
		log.Error(err.Error(), map[string]interface{}{})
		os.Exit(1)
	}

	if err := events.StartRuleConsumer(context.Background(), config.Loaded.Event, sched); err != nil {
		log.Error(err.Error(), map[string]interface{}{})
		os.Exit(1)
	}

	sched.Start()
	scheduler.StartTriggerLogPruner(context.Background(), db, config.Loaded.TriggerLog.RetentionDays)

	log.Info("Starting ittt-orchestrator rule-state manager", map[string]interface{}{})
	select {}
}
