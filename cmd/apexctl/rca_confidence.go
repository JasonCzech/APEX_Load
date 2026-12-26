package main

import (
	"encoding/json"
	"errors"
	"flag"
	"io"

	"github.com/jasonczech/apexload/pkg/rca"
)

const rcaConfidenceUsage = "usage: apexctl rca confidence fit --corpus DIR --model-version NAME --out FILE"

// executeRCAConfidence fits the engine's confidence model to a corpus:
//
//	apexctl rca confidence fit --corpus DIR --model-version NAME --out FILE
//
// The curve and what each word needs come from the calibration trials, and how
// often each word is right from the held-out ones. Reading those is an evaluation
// of the engine by them, so it is logged in the corpus's ledger.json before
// anything is shown. FILE gets the model alone, as pkg/rca/confidence_model.json
// is to hold it; what it was judged by is printed. The engine uses it once it is
// built with that file.
func executeRCAConfidence(args []string, out io.Writer) error {
	if len(args) == 0 || args[0] != "fit" {
		return errors.New(rcaConfidenceUsage)
	}
	flags := flag.NewFlagSet("rca confidence fit", flag.ContinueOnError)
	flags.SetOutput(out)
	corpus := flags.String("corpus", "", "corpus directory holding manifest.json")
	version := flags.String("model-version", "", "what to call the model, such as confidence.v1")
	outFile := flags.String("out", "", "file to write the model to")
	if err := flags.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if *corpus == "" || *version == "" || *outFile == "" || flags.NArg() != 0 {
		return errors.New(rcaConfidenceUsage)
	}
	manifest, err := readRCAEvalManifest(*corpus)
	if err != nil {
		return err
	}
	assessments, err := readRCAEvalAssessments(*corpus, manifest.Trials, rcaReplay{})
	if err != nil {
		return err
	}
	fit, err := rca.FitConfidenceModel(*version, manifest, assessments)
	if err != nil {
		return err
	}
	ledger, err := checkRCALedger(*corpus, manifest, assessments, rca.SplitHeldOut, false, false)
	if err != nil {
		return err
	}
	if err := writeRCALedger(*corpus, ledger); err != nil {
		return err
	}
	model, err := json.MarshalIndent(fit.Model, "", "  ")
	if err != nil {
		return err
	}
	report, err := json.MarshalIndent(fit, "", "  ")
	if err != nil {
		return err
	}
	if err := replaceFile(*outFile, append(model, '\n')); err != nil {
		return err
	}
	_, err = out.Write(append(report, '\n'))
	return err
}
